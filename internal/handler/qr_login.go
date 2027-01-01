package handler

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"draarl/internal/config"
	"draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/pkg/cache"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	qrLoginTTL        = 120 * time.Second
	qrLoginConfirmTTL = 30 * time.Second
	qrPollCookieName  = "draarl_qr_poll"
	qrPollCookiePath  = "/api/auth/qr"
	qrStatusPending   = "pending"
	qrStatusScanned   = "scanned"
	qrStatusConfirmed = "confirmed"
	qrStatusRejected  = "rejected"
	qrStatusExpired   = "expired"
	qrLoginURIPrefix  = "draarl://qr-login?token="
)

type qrLoginSession struct {
	Token             string    `json:"token"`
	PollSecret        string    `json:"poll_secret,omitempty"`
	Status            string    `json:"status"`
	ClientIP          string    `json:"client_ip"`
	IPLocation        string    `json:"ip_location,omitempty"`
	UserAgent         string    `json:"user_agent,omitempty"`
	ScannedByUserID   int       `json:"scanned_by_user_id,omitempty"`
	ScannedByCallSign string    `json:"scanned_by_callsign,omitempty"`
	ExchangeTicket    string    `json:"exchange_ticket,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	ExpiresAt         time.Time `json:"expires_at"`
}

type qrLoginStore interface {
	Set(ctx context.Context, session *qrLoginSession, ttl time.Duration) error
	Get(ctx context.Context, token string) (*qrLoginSession, bool, error)
	GetDel(ctx context.Context, token string) (*qrLoginSession, bool, error)
}

type memoryQRLoginEntry struct {
	session   qrLoginSession
	expiresAt time.Time
}

type memoryQRLoginStore struct {
	mu      sync.Mutex
	entries map[string]memoryQRLoginEntry
}

func newMemoryQRLoginStore() *memoryQRLoginStore {
	return &memoryQRLoginStore{entries: make(map[string]memoryQRLoginEntry)}
}

func (s *memoryQRLoginStore) Set(_ context.Context, session *qrLoginSession, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.entries {
		if now.After(v.expiresAt) {
			delete(s.entries, k)
		}
	}
	s.entries[session.Token] = memoryQRLoginEntry{session: *session, expiresAt: now.Add(ttl)}
	return nil
}

func (s *memoryQRLoginStore) Get(_ context.Context, token string) (*qrLoginSession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[token]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(s.entries, token)
		return nil, false, nil
	}
	copied := entry.session
	return &copied, true, nil
}

func (s *memoryQRLoginStore) GetDel(_ context.Context, token string) (*qrLoginSession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[token]
	delete(s.entries, token)
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false, nil
	}
	copied := entry.session
	return &copied, true, nil
}

type redisQRLoginStore struct {
	client *redis.Client
	prefix string
}

func (s *redisQRLoginStore) key(token string) string {
	return s.prefix + ":" + token
}

func (s *redisQRLoginStore) Set(ctx context.Context, session *qrLoginSession, ttl time.Duration) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, s.key(session.Token), raw, ttl).Err()
}

func (s *redisQRLoginStore) Get(ctx context.Context, token string) (*qrLoginSession, bool, error) {
	raw, err := s.client.Get(ctx, s.key(token)).Result()
	if err == redis.Nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var session qrLoginSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		return nil, false, err
	}
	return &session, true, nil
}

var qrGetDelScript = redis.NewScript(`
local v = redis.call('GET', KEYS[1])
if v then
  redis.call('DEL', KEYS[1])
end
return v
`)

func (s *redisQRLoginStore) GetDel(ctx context.Context, token string) (*qrLoginSession, bool, error) {
	// Atomic Lua script for Redis < 6.2 compatibility (GETDEL requires Redis >= 6.2).
	val, err := qrGetDelScript.Run(ctx, s.client, []string{s.key(token)}).Text()
	if err == redis.Nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var session qrLoginSession
	if err := json.Unmarshal([]byte(val), &session); err != nil {
		return nil, false, err
	}
	return &session, true, nil
}

var (
	qrStoreMu     sync.RWMutex
	activeQRStore qrLoginStore = newMemoryQRLoginStore()
)

func currentQRLoginStore() qrLoginStore {
	qrStoreMu.RLock()
	store := activeQRStore
	qrStoreMu.RUnlock()
	if store == nil {
		return newMemoryQRLoginStore()
	}
	return store
}

// InitQRLoginStore wires Redis storage for QR login sessions when available.
func InitQRLoginStore(cfg *config.Configuration) {
	qrStoreMu.Lock()
	defer qrStoreMu.Unlock()
	if cfg == nil || strings.TrimSpace(cfg.Redis.Host) == "" {
		activeQRStore = newMemoryQRLoginStore()
		return
	}
	client := redis.NewClient(&redis.Options{
		Addr:                  cfg.RedisAddr(),
		Password:              cfg.Redis.Password,
		DB:                    cfg.Redis.DB,
		DialTimeout:           2 * time.Second,
		ReadTimeout:           2 * time.Second,
		WriteTimeout:          2 * time.Second,
		ContextTimeoutEnabled: true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		log.Printf("[QR-LOGIN] Redis 不可用，降级为内存状态存储: %v", err)
		activeQRStore = newMemoryQRLoginStore()
		return
	}
	prefix := strings.TrimSuffix(strings.TrimSpace(cfg.Redis.Prefix), ":") + ":qr_login"
	activeQRStore = &redisQRLoginStore{client: client, prefix: prefix}
	log.Printf("[QR-LOGIN] 已启用 Redis 会话存储: %s", cfg.RedisAddr())
}

func generateRandomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func isValidQRToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

func remainingQRSeconds(expiresAt time.Time) int {
	sec := int(time.Until(expiresAt).Seconds())
	if sec < 0 {
		return 0
	}
	return sec
}

// CreateQRLogin creates a short-lived QR login session for Web login.
// POST /api/auth/qr/create
func CreateQRLogin(c *gin.Context) {
	setNoStore(c)
	token, err := generateRandomHex(32)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "生成二维码令牌失败"})
		return
	}
	pollSecret, err := generateRandomHex(32)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "生成二维码会话凭证失败"})
		return
	}
	now := time.Now()
	clientIP := c.ClientIP()
	session := &qrLoginSession{
		Token:      token,
		PollSecret: pollSecret,
		Status:     qrStatusPending,
		ClientIP:   clientIP,
		IPLocation: getIPLocation(clientIP),
		UserAgent:  truncateUserAgent(c.Request.UserAgent()),
		CreatedAt:  now,
		ExpiresAt:  now.Add(qrLoginTTL),
	}
	if err := currentQRLoginStore().Set(c.Request.Context(), session, qrLoginTTL); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "保存二维码会话失败"})
		return
	}
	// #nosec G124 -- Secure follows validated request transport; HttpOnly and SameSite are set.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     qrPollCookieName,
		Value:    pollSecret,
		Path:     qrPollCookiePath,
		MaxAge:   int(qrLoginTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   shouldUseSecureCookie(c),
	})
	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"qr_token":   token,
			"qr_content": qrLoginURIPrefix + token,
			"expires_in": int(qrLoginTTL.Seconds()),
		},
	})
}

func readQRPollCookie(c *gin.Context) string {
	val, err := c.Cookie(qrPollCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func matchesQRPollSecret(c *gin.Context, session *qrLoginSession) bool {
	if session == nil || !isValidQRToken(session.PollSecret) {
		return false
	}
	pollSecret := readQRPollCookie(c)
	if !isValidQRToken(pollSecret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(session.PollSecret), []byte(pollSecret)) == 1
}

func clearQRPollCookie(c *gin.Context) {
	// #nosec G124 -- Secure follows validated request transport; HttpOnly and SameSite are set.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     qrPollCookieName,
		Value:    "",
		Path:     qrPollCookiePath,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   shouldUseSecureCookie(c),
	})
}

func truncateUserAgent(raw string) string {
	ua := strings.TrimSpace(raw)
	if len(ua) > 160 {
		ua = ua[:160]
	}
	return ua
}

// GetQRLoginStatus polls the status of a QR login session.
// POST /api/auth/qr/status
func GetQRLoginStatus(c *gin.Context) {
	setNoStore(c)
	var req qrTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusExpired, "expires_in": 0}})
		return
	}
	token := strings.TrimSpace(req.Token)
	if !isValidQRToken(token) {
		c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusExpired, "expires_in": 0}})
		return
	}
	session, found, err := currentQRLoginStore().Get(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "查询二维码状态失败"})
		return
	}
	if !found || session == nil || time.Now().After(session.ExpiresAt) || !matchesQRPollSecret(c, session) {
		c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusExpired, "expires_in": 0}})
		return
	}
	data := gin.H{
		"status":     session.Status,
		"expires_in": remainingQRSeconds(session.ExpiresAt),
	}
	if session.Status == qrStatusScanned && session.ScannedByCallSign != "" {
		data["scanned_callsign"] = session.ScannedByCallSign
	}
	if session.Status == qrStatusConfirmed && session.ExchangeTicket != "" {
		data["exchange_ticket"] = session.ExchangeTicket
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "data": data})
}

type qrTokenRequest struct {
	Token string `json:"token" binding:"required"`
}

// ScanQRLogin marks a pending QR login session as scanned by the mobile user.
// POST /api/auth/qr/scan
func ScanQRLogin(c *gin.Context) {
	setNoStore(c)
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	var req qrTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil || !isValidQRToken(strings.TrimSpace(req.Token)) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的二维码"})
		return
	}
	token := strings.TrimSpace(req.Token)
	store := currentQRLoginStore()
	session, found, err := store.Get(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "读取二维码会话失败"})
		return
	}
	if !found || session == nil || time.Now().After(session.ExpiresAt) {
		writeErrorResponse(c, http.StatusGone, gin.H{"code": 410, "message": "二维码已过期"})
		return
	}
	if session.Status != qrStatusPending && !(session.Status == qrStatusScanned && session.ScannedByUserID == user.ID) {
		writeErrorResponse(c, http.StatusConflict, gin.H{"code": 409, "message": "该二维码已被其他端处理"})
		return
	}
	session.Status = qrStatusScanned
	session.ScannedByUserID = user.ID
	session.ScannedByCallSign = user.CallSign
	ttl := time.Until(session.ExpiresAt)
	if ttl <= 0 {
		writeErrorResponse(c, http.StatusGone, gin.H{"code": 410, "message": "二维码已过期"})
		return
	}
	if err := store.Set(c.Request.Context(), session, ttl); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "更新二维码状态失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"status":      qrStatusScanned,
			"client_ip":   session.ClientIP,
			"ip_location": session.IPLocation,
			"user_agent":  session.UserAgent,
			"expires_in":  remainingQRSeconds(session.ExpiresAt),
		},
	})
}

// ConfirmQRLogin approves a scanned QR login session and issues a one-time ticket.
// POST /api/auth/qr/confirm
func ConfirmQRLogin(c *gin.Context) {
	setNoStore(c)
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	if user.Status != 1 {
		writeErrorResponse(c, http.StatusForbidden, gin.H{"code": 403, "message": "用户已被禁用"})
		return
	}
	var req qrTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil || !isValidQRToken(strings.TrimSpace(req.Token)) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的二维码"})
		return
	}
	token := strings.TrimSpace(req.Token)
	store := currentQRLoginStore()
	session, found, err := store.Get(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "读取二维码会话失败"})
		return
	}
	if !found || session == nil || time.Now().After(session.ExpiresAt) {
		writeErrorResponse(c, http.StatusGone, gin.H{"code": 410, "message": "二维码已过期"})
		return
	}
	if session.Status != qrStatusScanned || session.ScannedByUserID != user.ID {
		writeErrorResponse(c, http.StatusConflict, gin.H{"code": 409, "message": "请先扫描二维码并核对登录信息"})
		return
	}
	ticket, err := generateRandomHex(32)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "签发登录票据失败"})
		return
	}
	session.Status = qrStatusConfirmed
	session.ScannedByUserID = user.ID
	session.ScannedByCallSign = user.CallSign
	session.ExchangeTicket = ticket
	session.ExpiresAt = time.Now().Add(qrLoginConfirmTTL)
	if err := store.Set(c.Request.Context(), session, qrLoginConfirmTTL); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "保存确认状态失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusConfirmed}})
}

// RejectQRLogin cancels a pending/scanned QR login session from mobile.
// POST /api/auth/qr/reject
func RejectQRLogin(c *gin.Context) {
	setNoStore(c)
	user, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	var req qrTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil || !isValidQRToken(strings.TrimSpace(req.Token)) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的二维码"})
		return
	}
	token := strings.TrimSpace(req.Token)
	store := currentQRLoginStore()
	session, found, err := store.Get(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "读取二维码会话失败"})
		return
	}
	if !found || session == nil {
		c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusExpired}})
		return
	}
	if session.Status == qrStatusScanned && session.ScannedByUserID != user.ID {
		writeErrorResponse(c, http.StatusConflict, gin.H{"code": 409, "message": "无权操作其他账号扫描的二维码"})
		return
	}
	session.Status = qrStatusRejected
	session.ExchangeTicket = ""
	session.ExpiresAt = time.Now().Add(15 * time.Second)
	_ = store.Set(c.Request.Context(), session, 15*time.Second)
	c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"status": qrStatusRejected}})
}

type qrExchangeRequest struct {
	Token          string `json:"token" binding:"required"`
	ExchangeTicket string `json:"exchange_ticket" binding:"required"`
}

// ExchangeQRLogin consumes a confirmed QR login session exactly once and
// issues standard access + HttpOnly refresh tokens identical to Login().
// POST /api/auth/qr/exchange
func ExchangeQRLogin(c *gin.Context) {
	setNoStore(c)
	var req qrExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "请求参数错误"})
		return
	}
	token := strings.TrimSpace(req.Token)
	ticket := strings.TrimSpace(req.ExchangeTicket)
	pollSecret := readQRPollCookie(c)
	if !isValidQRToken(token) || !isValidQRToken(ticket) || !isValidQRToken(pollSecret) {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "扫码登录票据无效或已过期"})
		return
	}

	store := currentQRLoginStore()
	peek, found, err := store.Get(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "校验扫码票据失败"})
		return
	}
	if !found || peek == nil || time.Now().After(peek.ExpiresAt) || peek.Status != qrStatusConfirmed {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "扫码登录票据无效或已过期"})
		return
	}
	if !isValidQRToken(peek.PollSecret) || subtle.ConstantTimeCompare([]byte(peek.PollSecret), []byte(pollSecret)) != 1 {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "扫码登录会话不匹配"})
		return
	}

	session, found, err := store.GetDel(c.Request.Context(), token)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "校验扫码票据失败"})
		return
	}
	if !found || session == nil || time.Now().After(session.ExpiresAt) || session.Status != qrStatusConfirmed {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "扫码登录票据无效或已过期"})
		return
	}
	if !isValidQRToken(session.PollSecret) || subtle.ConstantTimeCompare([]byte(session.PollSecret), []byte(pollSecret)) != 1 ||
		subtle.ConstantTimeCompare([]byte(session.ExchangeTicket), []byte(ticket)) != 1 {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "扫码登录票据无效"})
		return
	}
	clearQRPollCookie(c)

	repo := gormdb.NewUserRepository().WithContext(c.Request.Context())
	user, err := repo.GetUserByID(session.ScannedByUserID)
	if err != nil || user == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "用户不存在"})
		return
	}
	if user.Status != 1 {
		writeErrorResponse(c, http.StatusForbidden, gin.H{"code": 403, "message": "用户已被禁用"})
		return
	}

	clientIP := c.ClientIP()
	if err := repo.UpdateLastLogin(user.ID, clientIP); err != nil {
		log.Printf("扫码登录更新最后登录时间失败: %v", err)
	} else {
		now := time.Now()
		user.LastLoginTime = &now
		user.LastLoginIP = clientIP
		user.LoginErrTimes = 0
		if userCache := cache.GetUserCache(); userCache != nil {
			_ = userCache.InvalidateUser(c.Request.Context(), user.ID, user.Name)
		}
	}

	issued, err := issueAuthTokens(c, user)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "生成令牌失败"})
		return
	}
	oplog.AddLog(
		fmt.Sprintf("用户 %s (%s) 扫码登录成功，IP: %s", user.Name, user.CallSign, clientIP),
		"qr_login",
		user.ID,
		user.Name,
		user.CallSign,
		clientIP,
	)
	userData := buildLoginUserDataContext(c.Request.Context(), user)
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "登录成功",
		"data": gin.H{
			"token":              issued.AccessToken,
			"refresh_token":      issued.RefreshToken,
			"expires_in":         issued.AccessExpiresIn,
			"refresh_expires_in": issued.RefreshExpiresIn,
			"user":               userData,
		},
	})
}
