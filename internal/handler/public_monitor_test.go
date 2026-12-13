package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"draarl/internal/gormdb"

	"github.com/gin-gonic/gin"
)

func TestIsReservedPublicMonitorKey(t *testing.T) {
	for _, key := range []string{"public_monitor.enabled", "PUBLIC_MONITOR.boards", " public_monitor.max_connections "} {
		if !isReservedPublicMonitorKey(key) {
			t.Fatalf("expected %q to be reserved", key)
		}
	}
	for _, key := range []string{"system.name", "web.icp", "aprs.callsign"} {
		if isReservedPublicMonitorKey(key) {
			t.Fatalf("expected %q not to be reserved", key)
		}
	}
}

func TestUpdateConfigRejectsReservedPublicMonitorKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &SiteConfigHandler{}
	router := gin.New()
	router.PUT("/api/config", func(c *gin.Context) {
		c.Set("user", &gormdb.User{ID: 1, Name: "admin", CallSign: "BG0ADM", Roles: "admin"})
		h.UpdateConfig(c)
	})

	body, _ := json.Marshal(map[string]string{
		"key":      "public_monitor.enabled",
		"value":    "true",
		"category": "public_monitor",
	})
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting reserved public_monitor key, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUpdateGroupPublicMonitorValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &SiteConfigHandler{}
	router := gin.New()
	router.PUT("/api/admin/groups/:id/public-monitor", func(c *gin.Context) {
		if c.GetHeader("X-Test-Auth") == "1" {
			c.Set("user", &gormdb.User{ID: 1, Name: "admin", CallSign: "BG0ADM", Roles: "admin"})
		}
		h.UpdateGroupPublicMonitor(c)
	})

	// Unauthenticated -> 401
	req1 := httptest.NewRequest(http.MethodPut, "/api/admin/groups/999/public-monitor", bytes.NewReader([]byte(`{"allowed":true}`)))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without user, got %d", rec1.Code)
	}

	// Invalid group ID -> 400
	req2 := httptest.NewRequest(http.MethodPut, "/api/admin/groups/abc/public-monitor", bytes.NewReader([]byte(`{"allowed":true}`)))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Test-Auth", "1")
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-numeric group id, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}
