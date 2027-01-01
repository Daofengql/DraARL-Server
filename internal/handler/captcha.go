package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"draarl/internal/captcha"
	"draarl/internal/gormdb"
	"draarl/pkg/cache"

	"github.com/gin-gonic/gin"
)

var (
	captchaLoadersMu    sync.RWMutex
	publicCaptchaLoader = defaultLoadPublicCaptchaConfig
	fullCaptchaLoader   = defaultLoadFullCaptchaConfig
)

func defaultLoadPublicCaptchaConfig(ctx context.Context) (*gormdb.PublicCaptchaConfig, error) {
	if configCache := cache.GetConfigCache(); configCache != nil {
		return configCache.GetPublicCaptchaConfig(ctx)
	}
	if gormdb.Get() == nil {
		return gormdb.DefaultCaptchaConfig().PublicView(), nil
	}
	cfg, err := gormdb.GetSiteConfigRepo().WithContext(ctx).GetCaptchaConfig()
	if err != nil {
		return nil, err
	}
	return cfg.PublicView(), nil
}

func defaultLoadFullCaptchaConfig(ctx context.Context) (*gormdb.CaptchaConfig, error) {
	if gormdb.Get() == nil {
		return gormdb.DefaultCaptchaConfig(), nil
	}
	return gormdb.GetSiteConfigRepo().WithContext(ctx).GetCaptchaConfig()
}

func loadPublicCaptchaConfig(ctx context.Context) (*gormdb.PublicCaptchaConfig, error) {
	captchaLoadersMu.RLock()
	loader := publicCaptchaLoader
	captchaLoadersMu.RUnlock()
	return loader(ctx)
}

func loadFullCaptchaConfig(ctx context.Context) (*gormdb.CaptchaConfig, error) {
	captchaLoadersMu.RLock()
	loader := fullCaptchaLoader
	captchaLoadersMu.RUnlock()
	return loader(ctx)
}

// SetCaptchaConfigLoadersForTest overrides captcha config loaders for tests and returns a restore function.
func SetCaptchaConfigLoadersForTest(
	pub func(context.Context) (*gormdb.PublicCaptchaConfig, error),
	full func(context.Context) (*gormdb.CaptchaConfig, error),
) func() {
	captchaLoadersMu.Lock()
	prevPub := publicCaptchaLoader
	prevFull := fullCaptchaLoader
	if pub != nil {
		publicCaptchaLoader = pub
	}
	if full != nil {
		fullCaptchaLoader = full
	}
	captchaLoadersMu.Unlock()
	return func() {
		captchaLoadersMu.Lock()
		publicCaptchaLoader = prevPub
		fullCaptchaLoader = prevFull
		captchaLoadersMu.Unlock()
	}
}

// VerifyCaptchaCodeWithIP verifies either a system image captcha or an IP-bound third-party proof
// strictly according to the currently active captcha provider.
func VerifyCaptchaCodeWithIP(ctx context.Context, captchaID, captchaCode, clientIP string) bool {
	id := strings.TrimSpace(captchaID)
	code := strings.TrimSpace(captchaCode)
	if id == "" || code == "" || len(id) > 128 || len(code) > 128 {
		return false
	}
	cfg, err := loadPublicCaptchaConfig(ctx)
	if err != nil || cfg == nil {
		return false
	}
	if cfg.Provider == gormdb.CaptchaProviderGeetest {
		prefix := fmt.Sprintf("gt.%d.", cfg.Revision)
		if !strings.HasPrefix(id, prefix) {
			return false
		}
		ok, consumeErr := captcha.ConsumeVendorProof(ctx, id, code, clientIP)
		return consumeErr == nil && ok
	}
	if strings.HasPrefix(id, "gt.") {
		return false
	}
	return captcha.Verify(id, code, true)
}

// VerifyCaptchaCode verifies a captcha code without client IP context (legacy helper).
func VerifyCaptchaCode(captchaID, captchaCode string) bool {
	return VerifyCaptchaCodeWithIP(context.Background(), captchaID, captchaCode, "")
}

// GetCaptcha issues either a system image captcha or a GeeTest v4 challenge bound to the client IP.
func GetCaptcha(c *gin.Context) {
	setNoStore(c)
	ctx := c.Request.Context()
	cfg, err := loadPublicCaptchaConfig(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "获取验证码配置失败",
		})
		return
	}

	if cfg != nil && cfg.Provider == gormdb.CaptchaProviderGeetest && captcha.IsValidGeetestID(cfg.GeetestCaptchaID) {
		nonce, genErr := captcha.GenerateRandomHex(16)
		if genErr != nil {
			writeErrorResponse(c, http.StatusInternalServerError, gin.H{
				"code":    500,
				"message": "生成验证码失败",
			})
			return
		}
		challengeID := fmt.Sprintf("gt.%d.%s", cfg.Revision, nonce)
		if storeErr := captcha.IssueVendorChallenge(ctx, challengeID, c.ClientIP(), 5*time.Minute); storeErr != nil {
			writeErrorResponse(c, http.StatusInternalServerError, gin.H{
				"code":    500,
				"message": "保存验证码状态失败",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"code":    200,
			"message": "成功",
			"data": &captcha.CaptchaResult{
				ID:           challengeID,
				Image:        "",
				Expire:       300,
				Provider:     gormdb.CaptchaProviderGeetest,
				PublicConfig: map[string]string{"captcha_id": cfg.GeetestCaptchaID},
			},
		})
		return
	}

	result, err := captcha.Generate()
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "生成验证码失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data":    result,
	})
}

// VerifyVendorCaptchaRequest exchanges a GeeTest v4 validation result for a single-use IP-bound proof.
type VerifyVendorCaptchaRequest struct {
	CaptchaID     string `json:"captcha_id" binding:"required"`
	Token         string `json:"token"`
	LotNumber     string `json:"lot_number"`
	CaptchaOutput string `json:"captcha_output"`
	PassToken     string `json:"pass_token"`
	GenTime       string `json:"gen_time"`
}

// VerifyVendorCaptcha verifies a GeeTest v4 client result server-side and returns a short-lived proof code.
func VerifyVendorCaptcha(c *gin.Context) {
	setNoStore(c)
	var req VerifyVendorCaptchaRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "请求参数错误",
		})
		return
	}
	req.CaptchaID = strings.TrimSpace(req.CaptchaID)
	if req.CaptchaID == "" || len(req.CaptchaID) > 128 {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证参数无效",
		})
		return
	}

	proofPayload := strings.TrimSpace(req.Token)
	if proofPayload == "" {
		raw, err := json.Marshal(captcha.GeetestProof{
			LotNumber:     strings.TrimSpace(req.LotNumber),
			CaptchaOutput: strings.TrimSpace(req.CaptchaOutput),
			PassToken:     strings.TrimSpace(req.PassToken),
			GenTime:       strings.TrimSpace(req.GenTime),
		})
		if err != nil {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "安全验证参数无效",
			})
			return
		}
		proofPayload = string(raw)
	}
	proof, err := captcha.ParseGeetestProof(proofPayload)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证参数无效",
		})
		return
	}
	if !captcha.IsGeetestProofFresh(proof, time.Now(), 10*time.Minute) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证已过期，请重新验证",
		})
		return
	}

	ctx := c.Request.Context()
	cfg, err := loadFullCaptchaConfig(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "获取验证码配置失败",
		})
		return
	}
	if cfg == nil ||
		cfg.Provider != gormdb.CaptchaProviderGeetest ||
		!captcha.IsValidGeetestID(cfg.GeetestCaptchaID) ||
		strings.TrimSpace(cfg.GeetestCaptchaKey) == "" ||
		!strings.HasPrefix(req.CaptchaID, fmt.Sprintf("gt.%d.", cfg.Revision)) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "验证码配置已变更或已过期，请刷新重试",
		})
		return
	}

	clientIP := c.ClientIP()
	ok, err := captcha.ConsumeVendorChallenge(ctx, req.CaptchaID, clientIP)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "校验验证状态失败",
		})
		return
	}
	if !ok {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证已过期，请重新验证",
		})
		return
	}

	claimed, err := captcha.ClaimVendorTicket(ctx, gormdb.CaptchaProviderGeetest, strings.ToLower(proof.LotNumber), 10*time.Minute)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "校验验证状态失败",
		})
		return
	}
	if !claimed {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证已失效，请重新验证",
		})
		return
	}

	verifyCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	verified, err := captcha.VerifyGeetestV4(verifyCtx, cfg.GeetestCaptchaID, cfg.GeetestCaptchaKey, proof)
	if err != nil {
		writeErrorResponse(c, http.StatusServiceUnavailable, gin.H{
			"code":    503,
			"message": "安全验证服务暂时不可用，请稍后重试",
		})
		return
	}
	if !verified {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "安全验证未通过，请重试",
		})
		return
	}

	code, err := captcha.GenerateRandomHex(24)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "生成验证凭证失败",
		})
		return
	}
	if err := captcha.StoreVendorProof(ctx, req.CaptchaID, code, clientIP, 2*time.Minute); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "保存验证凭证失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "验证成功",
		"data": gin.H{
			"captcha_id":   req.CaptchaID,
			"captcha_code": code,
			"expire":       120,
		},
	})
}

// VerifyCaptchaRequest 验证图片验证码请求
type VerifyCaptchaRequest struct {
	CaptchaID   string `json:"captcha_id" binding:"required"`
	CaptchaCode string `json:"captcha_code" binding:"required"`
}

// VerifyCaptcha 验证图片验证码（仅用于测试）
func VerifyCaptcha(c *gin.Context) {
	var req VerifyCaptchaRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "请求参数错误",
		})
		return
	}

	if !VerifyCaptchaCodeWithIP(c.Request.Context(), req.CaptchaID, req.CaptchaCode, c.ClientIP()) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "验证码错误或已过期",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "验证成功",
	})
}
