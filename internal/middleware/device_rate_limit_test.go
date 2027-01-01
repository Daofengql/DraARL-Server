package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestCaptchaRateLimitRejectsFrequentRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldLimiter := deviceRateLimiter
	defer func() {
		deviceRateLimiter = oldLimiter
	}()

	deviceRateLimiter = &DeviceRateLimiter{
		limits: make(map[string]*RateLimitEntry),
		rules: map[string]RateLimitRule{
			"captcha-ip-burst": {
				Key:    "ip",
				Limit:  2,
				Window: time.Minute,
			},
			"captcha-ip-minute": {
				Key:    "ip",
				Limit:  10,
				Window: time.Minute,
			},
		},
	}

	engine := gin.New()
	engine.GET("/api/captcha", CaptchaRateLimit(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"code": 200})
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/captcha", nil)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusOK {
			t.Fatalf("expected request %d to pass, got %d", i+1, recorder.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/captcha", nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected third request to be rate limited, got %d", recorder.Code)
	}
}

func TestQRCreateAndCaptchaVerifyUseIndependentBuckets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldLimiter := deviceRateLimiter
	defer func() {
		deviceRateLimiter = oldLimiter
	}()
	deviceRateLimiter = newDeviceRateLimiter()

	engine := gin.New()
	engine.GET("/api/captcha", CaptchaRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })
	engine.POST("/api/auth/qr/create", QRLoginCreateRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })
	engine.POST("/api/captcha/verify", CaptchaVerifyRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })

	// Exhaust captcha burst limit (5 / 10s).
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/captcha", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("captcha request %d failed: %d", i+1, rec.Code)
		}
	}
	blocked := httptest.NewRecorder()
	engine.ServeHTTP(blocked, httptest.NewRequest(http.MethodGet, "/api/captcha", nil))
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 6th captcha request to hit 429, got %d", blocked.Code)
	}

	// Independent QR create & captcha verify buckets remain unaffected.
	qrRec := httptest.NewRecorder()
	engine.ServeHTTP(qrRec, httptest.NewRequest(http.MethodPost, "/api/auth/qr/create", nil))
	if qrRec.Code != http.StatusOK {
		t.Fatalf("expected qr/create to use independent bucket, got %d", qrRec.Code)
	}
	verifyRec := httptest.NewRecorder()
	engine.ServeHTTP(verifyRec, httptest.NewRequest(http.MethodPost, "/api/captcha/verify", nil))
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("expected captcha/verify to use independent bucket, got %d", verifyRec.Code)
	}
}

func TestBindPollingAllowsJitterAndReturnsRecoverableWait(t *testing.T) {
	old := deviceRateLimiter
	deviceRateLimiter = newDeviceRateLimiter()
	defer func() { deviceRateLimiter = old }()
	engine := gin.New()
	engine.POST("/confirm", ConfirmBindRateLimit(), func(c *gin.Context) { c.Status(200) })
	request := func(mac string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/confirm", strings.NewReader(`{"mac":"`+mac+`"}`)))
		return recorder
	}
	for _, mac := range []string{"AA:BB:CC:DD:EE:FF", "aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF"} {
		if got := request(mac); got.Code != 200 {
			t.Fatalf("normal repeated poll rejected: %d", got.Code)
		}
	}
	blocked := request("aa:bb:cc:dd:ee:ff")
	var payload struct {
		Data struct {
			RetryAfter int `json:"retry_after"`
		} `json:"data"`
	}
	_ = json.Unmarshal(blocked.Body.Bytes(), &payload)
	header, _ := strconv.Atoi(blocked.Header().Get("Retry-After"))
	if blocked.Code != 429 || header != 5 || payload.Data.RetryAfter != header {
		t.Fatalf("unusable retry metadata: %d %s", blocked.Code, blocked.Body.String())
	}
	deviceRateLimiter.mu.Lock()
	for key, entry := range deviceRateLimiter.limits {
		if strings.HasPrefix(key, "confirm-bind-ip:") && entry.Count != 3 {
			t.Fatal("rejected request consumed NAT bucket")
		}
		if strings.HasPrefix(key, "confirm-bind-burst:") {
			entry.ExpiresAt = time.Now().Add(-time.Second)
		}
	}
	deviceRateLimiter.mu.Unlock()
	if got := request("AA:BB:CC:DD:EE:FF"); got.Code != 200 {
		t.Fatal("poll did not recover after wait")
	}
}

func TestDynamicCodeRateLimitDefaults(t *testing.T) {
	limiter := newDeviceRateLimiter()
	tests := []struct {
		name   string
		limit  int
		window time.Duration
	}{
		{name: "request-code-ip", limit: 30, window: time.Minute},
		{name: "request-code-mac", limit: 10, window: time.Minute},
		{name: "bind-user", limit: 20, window: time.Minute},
	}

	for _, tt := range tests {
		rule, ok := limiter.rules[tt.name]
		if !ok {
			t.Fatalf("missing rate limit rule %q", tt.name)
		}
		if rule.Limit != tt.limit || rule.Window != tt.window {
			t.Errorf("rule %q = %d/%s, want %d/%s", tt.name, rule.Limit, rule.Window, tt.limit, tt.window)
		}
	}
}

func TestGroupJoinPasswordRateLimitDefaults(t *testing.T) {
	limiter := newDeviceRateLimiter()
	for name, want := range map[string]RateLimitRule{
		"group-join-password-ip":   {Key: "ip", Limit: 30, Window: time.Minute},
		"group-join-password-user": {Key: "user", Limit: 10, Window: time.Minute},
	} {
		got, ok := limiter.rules[name]
		if !ok || got.Key != want.Key || got.Limit != want.Limit || got.Window != want.Window {
			t.Fatalf("rule %q = %#v, want %#v", name, got, want)
		}
	}
}

func TestCheckGroupJoinPasswordRateLimitChargesAuthenticatedUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldLimiter := deviceRateLimiter
	defer func() { deviceRateLimiter = oldLimiter }()
	deviceRateLimiter = newDeviceRateLimiter()

	for i := 0; i < 10; i++ {
		context, recorder := newGroupPasswordRateLimitContext("alice", "192.0.2.40:10000")
		if !CheckGroupJoinPasswordRateLimit(context) {
			t.Fatalf("attempt %d was unexpectedly rejected with status %d", i+1, recorder.Code)
		}
	}
	context, recorder := newGroupPasswordRateLimitContext("alice", "192.0.2.40:10000")
	if CheckGroupJoinPasswordRateLimit(context) {
		t.Fatal("eleventh password attempt for one user was allowed")
	}
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limit status=%d, want %d", recorder.Code, http.StatusTooManyRequests)
	}
}

func newGroupPasswordRateLimitContext(username, remoteAddr string) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/groups/1/join", nil)
	request.RemoteAddr = remoteAddr
	context, _ := gin.CreateTestContext(recorder)
	context.Request = request
	context.Set("username", username)
	return context, recorder
}

func TestPublicClientResourceRateLimitDefaults(t *testing.T) {
	limiter := newDeviceRateLimiter()
	rule, ok := limiter.rules["public-client-resource-ip"]
	if !ok {
		t.Fatal("missing public client resource IP rate limit")
	}
	if rule.Limit != 30 || rule.Window != time.Minute || rule.Key != "ip" {
		t.Fatalf("public client resource rule=%#v, want 30 requests per IP per minute", rule)
	}
}

func TestCenterPeerAdmissionRateLimitDefaults(t *testing.T) {
	limiter := newDeviceRateLimiter()
	for name, want := range map[string]RateLimitRule{
		"center-peer-admit-ip-burst":  {Key: "ip", Limit: 10, Window: 10 * time.Second},
		"center-peer-admit-ip-minute": {Key: "ip", Limit: 60, Window: time.Minute},
	} {
		got, ok := limiter.rules[name]
		if !ok || got.Key != want.Key || got.Limit != want.Limit || got.Window != want.Window {
			t.Fatalf("rule %q = %#v, want %#v", name, got, want)
		}
	}
}

func TestAccessDiscoveryTokenLimiterSupportsSharedNATButCapsEachUser(t *testing.T) {
	limiter := newDeviceRateLimiter()
	if got := accessDiscoveryTokenPrincipalKey("203.0.113.10", " Alice "); got != "203.0.113.10\x00alice" {
		t.Fatalf("normalized discovery principal = %q", got)
	}
	for i := 0; i < 50; i++ {
		if allowed, _ := limiter.checkLimit("access-discovery-token-ip-burst", "203.0.113.10", "203.0.113.10"); !allowed {
			t.Fatalf("shared NAT was blocked at distinct request %d", i+1)
		}
		if allowed, _ := limiter.checkLimit("access-discovery-token-user", accessDiscoveryTokenPrincipalKey("203.0.113.10", "user-"+intToStr(i)), "203.0.113.10"); !allowed {
			t.Fatalf("distinct user %d under shared NAT was blocked", i)
		}
	}
	for i := 0; i < 10; i++ {
		if allowed, _ := limiter.checkLimit("access-discovery-token-user", accessDiscoveryTokenPrincipalKey("203.0.113.10", "one-user"), "203.0.113.10"); !allowed {
			t.Fatalf("one user was blocked before configured limit at %d", i+1)
		}
	}
	if allowed, _ := limiter.checkLimit("access-discovery-token-user", accessDiscoveryTokenPrincipalKey("203.0.113.10", "one-user"), "203.0.113.10"); allowed {
		t.Fatal("one user exceeded the configured minute limit")
	}
	if allowed, _ := limiter.checkLimit("access-discovery-token-user", accessDiscoveryTokenPrincipalKey("198.51.100.20", "one-user"), "198.51.100.20"); !allowed {
		t.Fatal("one source IP exhausted another source IP's unauthenticated username bucket")
	}
}

func TestDeviceRateLimiterCleanupAdvancesAcrossBoundedBatches(t *testing.T) {
	limiter := newDeviceRateLimiter()
	now := time.Now()
	limiter.mu.Lock()
	for i := 0; i < 65; i++ {
		key := "stale:" + intToStr(i)
		limiter.limits[key] = &RateLimitEntry{ExpiresAt: now.Add(-time.Second)}
		limiter.orderIndex[key] = len(limiter.order)
		limiter.order = append(limiter.order, key)
	}
	limiter.pruneExpiredLocked(now, 64)
	if len(limiter.limits) != 1 {
		limiter.mu.Unlock()
		t.Fatalf("first bounded cleanup entries=%d, want 1", len(limiter.limits))
	}
	limiter.pruneExpiredLocked(now, 64)
	remaining := len(limiter.limits)
	limiter.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("second bounded cleanup entries=%d, want 0", remaining)
	}
}

func TestInitDeviceRateLimiterStopsPreviousCleanup(t *testing.T) {
	previous := deviceRateLimiter
	first := newDeviceRateLimiter()
	deviceRateLimiter = first
	InitDeviceRateLimiter()
	current := deviceRateLimiter
	t.Cleanup(func() {
		current.stop()
		deviceRateLimiter = previous
	})
	if current == first {
		t.Fatal("device rate limiter was not replaced")
	}
	select {
	case <-first.stopCh:
	default:
		t.Fatal("previous device rate limiter cleanup was not stopped")
	}
}
