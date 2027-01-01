package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"draarl/internal/captcha"
	"draarl/internal/gormdb"

	"github.com/gin-gonic/gin"
)

func TestGetCaptchaSystemAndGeetestModes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	captcha.InitVendorStore(nil)

	t.Run("system mode returns image and no-store header", func(t *testing.T) {
		restore := SetCaptchaConfigLoadersForTest(
			func(context.Context) (*gormdb.PublicCaptchaConfig, error) {
				return gormdb.DefaultCaptchaConfig().PublicView(), nil
			},
			func(context.Context) (*gormdb.CaptchaConfig, error) {
				return gormdb.DefaultCaptchaConfig(), nil
			},
		)
		defer restore()

		router := gin.New()
		router.GET("/api/captcha", GetCaptcha)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/captcha", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("expected no-store Cache-Control, got %q", cc)
		}
		var resp struct {
			Data captcha.CaptchaResult `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Provider != gormdb.CaptchaProviderSystem || resp.Data.Image == "" {
			t.Fatalf("unexpected system captcha payload: %+v", resp.Data)
		}
	})

	t.Run("geetest mode returns IP-bound challenge", func(t *testing.T) {
		const gtID = "0123456789abcdef0123456789abcdef"
		restore := SetCaptchaConfigLoadersForTest(
			func(context.Context) (*gormdb.PublicCaptchaConfig, error) {
				return &gormdb.PublicCaptchaConfig{
					Provider:         gormdb.CaptchaProviderGeetest,
					GeetestCaptchaID: gtID,
					Revision:         3,
				}, nil
			},
			func(context.Context) (*gormdb.CaptchaConfig, error) {
				return &gormdb.CaptchaConfig{
					Provider:             gormdb.CaptchaProviderGeetest,
					GeetestCaptchaID:     gtID,
					GeetestCaptchaKey:    "secret-key",
					GeetestKeyConfigured: true,
					Revision:             3,
				}, nil
			},
		)
		defer restore()

		router := gin.New()
		router.GET("/api/captcha", GetCaptcha)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/captcha", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data captcha.CaptchaResult `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Provider != gormdb.CaptchaProviderGeetest ||
			!strings.HasPrefix(resp.Data.ID, "gt.3.") ||
			resp.Data.PublicConfig["captcha_id"] != gtID {
			t.Fatalf("unexpected geetest captcha payload: %+v", resp.Data)
		}
	})
}

func TestVerifyVendorCaptchaAndCrossProviderEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const gtID = "0123456789abcdef0123456789abcdef"
	const gtKey = "secret-key"

	captcha.InitVendorStore(nil)

	upstreamStatus := http.StatusOK
	upstreamResult := "success"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(upstreamStatus)
		_, _ = w.Write([]byte(`{"result":"` + upstreamResult + `"}`))
	}))
	defer srv.Close()
	restoreVerifier := captcha.SetGeetestVerifierForTest(captcha.NewGeetestVerifier(srv.URL, srv.Client()))
	defer restoreVerifier()

	activeRev := int64(5)
	activeProvider := gormdb.CaptchaProviderGeetest
	restoreLoaders := SetCaptchaConfigLoadersForTest(
		func(context.Context) (*gormdb.PublicCaptchaConfig, error) {
			return &gormdb.PublicCaptchaConfig{
				Provider:         activeProvider,
				GeetestCaptchaID: gtID,
				Revision:         activeRev,
			}, nil
		},
		func(context.Context) (*gormdb.CaptchaConfig, error) {
			return &gormdb.CaptchaConfig{
				Provider:             activeProvider,
				GeetestCaptchaID:     gtID,
				GeetestCaptchaKey:    gtKey,
				GeetestKeyConfigured: true,
				Revision:             activeRev,
			}, nil
		},
	)
	defer restoreLoaders()

	router := gin.New()
	router.GET("/api/captcha", GetCaptcha)
	router.POST("/api/captcha/verify", VerifyVendorCaptcha)

	issueChallenge := func(ip string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/captcha", nil)
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("issue challenge failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data captcha.CaptchaResult `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp.Data.ID
	}

	freshGenTime := strconv.FormatInt(time.Now().Unix(), 10)
	makeToken := func(lot string) string {
		raw, _ := json.Marshal(captcha.GeetestProof{
			LotNumber:     lot,
			CaptchaOutput: "out",
			PassToken:     "pass",
			GenTime:       freshGenTime,
		})
		return string(raw)
	}

	// Happy path with token JSON string.
	id1 := issueChallenge("203.0.113.10")
	body1, _ := json.Marshal(map[string]string{
		"captcha_id": id1,
		"token":      makeToken("11111111111111111111111111111111"),
	})
	req1 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body1))
	req1.Header.Set("Content-Type", "application/json")
	req1.RemoteAddr = "203.0.113.10:12345"
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}
	var verifyResp struct {
		Data struct {
			CaptchaID   string `json:"captcha_id"`
			CaptchaCode string `json:"captcha_code"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec1.Body.Bytes(), &verifyResp)
	if VerifyCaptchaCodeWithIP(context.Background(), verifyResp.Data.CaptchaID, verifyResp.Data.CaptchaCode, "203.0.113.99") {
		t.Fatal("proof must not validate for a different IP")
	}

	// Fresh challenge with 4-field flat payload.
	id2 := issueChallenge("203.0.113.10")
	body2, _ := json.Marshal(map[string]string{
		"captcha_id":     id2,
		"lot_number":     "22222222222222222222222222222222",
		"captcha_output": "out",
		"pass_token":     "pass",
		"gen_time":       freshGenTime,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	req2.RemoteAddr = "203.0.113.10:12345"
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for flat payload, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &verifyResp)
	if !VerifyCaptchaCodeWithIP(context.Background(), verifyResp.Data.CaptchaID, verifyResp.Data.CaptchaCode, "203.0.113.10") {
		t.Fatal("expected proof to validate once for matching IP")
	}
	if VerifyCaptchaCodeWithIP(context.Background(), verifyResp.Data.CaptchaID, verifyResp.Data.CaptchaCode, "203.0.113.10") {
		t.Fatal("expected proof replay to fail")
	}

	// Replay same lot_number with a new challenge fails.
	id3 := issueChallenge("203.0.113.10")
	body3, _ := json.Marshal(map[string]string{
		"captcha_id": id3,
		"token":      makeToken("22222222222222222222222222222222"),
	})
	req3 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body3))
	req3.Header.Set("Content-Type", "application/json")
	req3.RemoteAddr = "203.0.113.10:12345"
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on lot_number replay, got %d body=%s", rec3.Code, rec3.Body.String())
	}

	// Wrong IP on verify fails.
	id4 := issueChallenge("203.0.113.10")
	body4, _ := json.Marshal(map[string]string{
		"captcha_id": id4,
		"token":      makeToken("33333333333333333333333333333333"),
	})
	req4 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body4))
	req4.Header.Set("Content-Type", "application/json")
	req4.RemoteAddr = "203.0.113.55:12345"
	rec4 := httptest.NewRecorder()
	router.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on wrong IP, got %d body=%s", rec4.Code, rec4.Body.String())
	}

	// Revision mismatch fails.
	id5 := issueChallenge("203.0.113.10")
	activeRev = 6
	body5, _ := json.Marshal(map[string]string{
		"captcha_id": id5,
		"token":      makeToken("44444444444444444444444444444444"),
	})
	req5 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body5))
	req5.Header.Set("Content-Type", "application/json")
	req5.RemoteAddr = "203.0.113.10:12345"
	rec5 := httptest.NewRecorder()
	router.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on revision mismatch, got %d body=%s", rec5.Code, rec5.Body.String())
	}
	activeRev = 5

	// Upstream error fails closed with 503.
	upstreamStatus = http.StatusInternalServerError
	id6 := issueChallenge("203.0.113.10")
	body6, _ := json.Marshal(map[string]string{
		"captcha_id": id6,
		"token":      makeToken("55555555555555555555555555555555"),
	})
	req6 := httptest.NewRequest(http.MethodPost, "/api/captcha/verify", bytes.NewReader(body6))
	req6.Header.Set("Content-Type", "application/json")
	req6.RemoteAddr = "203.0.113.10:12345"
	rec6 := httptest.NewRecorder()
	router.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on upstream error, got %d body=%s", rec6.Code, rec6.Body.String())
	}
	upstreamStatus = http.StatusOK

	// Cross-provider enforcement: image ID rejected in geetest mode, gt.* rejected in system mode.
	sysRes, err := captcha.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if VerifyCaptchaCodeWithIP(context.Background(), sysRes.ID, "12345", "203.0.113.10") {
		t.Fatal("system captcha must be rejected while geetest is active")
	}
	activeProvider = gormdb.CaptchaProviderSystem
	if VerifyCaptchaCodeWithIP(context.Background(), "gt.5.abc", "somecode", "203.0.113.10") {
		t.Fatal("vendor captcha proof must be rejected while system provider is active")
	}
}

func TestCaptchaConfigValidationAndReservation(t *testing.T) {
	if !isReservedCaptchaKey("captcha.provider") || !isReservedCaptchaKey(" CAPTCHA.geetest_secret_key ") {
		t.Fatal("expected captcha.* keys to be reserved")
	}
	if isReservedCaptchaKey("system.name") {
		t.Fatal("unexpected reserved key")
	}

	// Generic PUT /api/config rejects captcha.* keys.
	gin.SetMode(gin.TestMode)
	h := &SiteConfigHandler{}
	router := gin.New()
	router.PUT("/api/config", func(c *gin.Context) {
		c.Set("user", &gormdb.User{ID: 1, Name: "admin", CallSign: "BG0ADM", Roles: "admin"})
		h.UpdateConfig(c)
	})
	body, _ := json.Marshal(map[string]string{"key": "captcha.provider", "value": "geetest", "category": "captcha"})
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting reserved captcha key, got %d body=%s", rec.Code, rec.Body.String())
	}

	const validID = "0123456789abcdef0123456789abcdef"
	// Enabling geetest without valid ID or key fails.
	if _, _, errMsg := resolveNextCaptchaConfig(nil, UpdateCaptchaConfigRequest{Provider: "geetest"}); errMsg == "" {
		t.Fatal("expected validation error without geetest ID")
	}
	if _, _, errMsg := resolveNextCaptchaConfig(nil, UpdateCaptchaConfigRequest{Provider: "geetest", GeetestCaptchaID: "bad"}); errMsg == "" {
		t.Fatal("expected validation error for bad geetest ID")
	}
	if _, _, errMsg := resolveNextCaptchaConfig(nil, UpdateCaptchaConfigRequest{Provider: "geetest", GeetestCaptchaID: validID}); errMsg == "" {
		t.Fatal("expected validation error without geetest key")
	}
	if _, _, errMsg := resolveNextCaptchaConfig(nil, UpdateCaptchaConfigRequest{Provider: "other"}); errMsg == "" {
		t.Fatal("expected validation error for unsupported provider")
	}

	// Saving valid geetest config bumps revision and never leaks key in response.
	next, action, errMsg := resolveNextCaptchaConfig(nil, UpdateCaptchaConfigRequest{
		Provider:          "geetest",
		GeetestCaptchaID:  validID,
		GeetestCaptchaKey: "secret-123",
	})
	if errMsg != "" || action != "updated" || next.Revision != 2 || !next.GeetestKeyConfigured {
		t.Fatalf("unexpected next config: cfg=%+v action=%s err=%s", next, action, errMsg)
	}
	resp := toCaptchaConfigResponse(&next)
	if resp.GeetestCaptchaKey != "" || !resp.GeetestKeyConfigured || resp.Revision != 2 {
		t.Fatalf("response leaked secret or lost state: %+v", resp)
	}

	// Blank key preserves existing secret.
	kept, action, errMsg := resolveNextCaptchaConfig(&next, UpdateCaptchaConfigRequest{
		Provider:         "geetest",
		GeetestCaptchaID: validID,
	})
	if errMsg != "" || action != "unchanged" || kept.GeetestCaptchaKey != "secret-123" || kept.Revision != 3 {
		t.Fatalf("expected secret to be preserved: cfg=%+v action=%s err=%s", kept, action, errMsg)
	}

	// ClearGeetestKey allowed when switching back to system, rejected when staying on geetest.
	if _, _, errMsg := resolveNextCaptchaConfig(&kept, UpdateCaptchaConfigRequest{
		Provider:         "geetest",
		GeetestCaptchaID: validID,
		ClearGeetestKey:  true,
	}); errMsg == "" {
		t.Fatal("expected error when clearing key while keeping geetest enabled")
	}
	cleared, action, errMsg := resolveNextCaptchaConfig(&kept, UpdateCaptchaConfigRequest{
		Provider:         "system",
		GeetestCaptchaID: validID,
		ClearGeetestKey:  true,
	})
	if errMsg != "" || action != "cleared" || cleared.GeetestCaptchaKey != "" || cleared.GeetestKeyConfigured || cleared.Revision != 4 {
		t.Fatalf("expected key to clear cleanly: cfg=%+v action=%s err=%s", cleared, action, errMsg)
	}
}
