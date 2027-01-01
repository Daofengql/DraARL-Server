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

func TestQRLoginStateMachineAndOneTimeTicket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	qrStoreMu.Lock()
	activeQRStore = newMemoryQRLoginStore()
	qrStoreMu.Unlock()

	user := &gormdb.User{ID: 7, Name: "alice", CallSign: "BG5ALI", Status: 1, ApprovalStatus: 1}
	other := &gormdb.User{ID: 8, Name: "bob", CallSign: "BG5BOB", Status: 1, ApprovalStatus: 1}

	r := gin.New()
	r.POST("/qr/create", CreateQRLogin)
	r.POST("/qr/status", GetQRLoginStatus)
	r.POST("/qr/scan", func(c *gin.Context) {
		if c.GetHeader("X-User") == "bob" {
			c.Set("user", other)
			c.Set("user_id", other.ID)
		} else {
			c.Set("user", user)
			c.Set("user_id", user.ID)
		}
		ScanQRLogin(c)
	})
	r.POST("/qr/confirm", func(c *gin.Context) {
		if c.GetHeader("X-User") == "bob" {
			c.Set("user", other)
			c.Set("user_id", other.ID)
		} else {
			c.Set("user", user)
			c.Set("user_id", user.ID)
		}
		ConfirmQRLogin(c)
	})
	r.POST("/qr/reject", func(c *gin.Context) {
		c.Set("user", user)
		c.Set("user_id", user.ID)
		RejectQRLogin(c)
	})

	// 1. Create
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/qr/create", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("create code=%d body=%s", w.Code, w.Body.String())
	}
	var createResp struct {
		Data struct {
			Token   string `json:"qr_token"`
			Content string `json:"qr_content"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatal(err)
	}
	token := createResp.Data.Token
	if !isValidQRToken(token) || createResp.Data.Content != qrLoginTokenPrefix+token {
		t.Fatalf("unexpected create payload: %+v", createResp.Data)
	}

	// 2. Scan by alice
	body, _ := json.Marshal(map[string]string{"token": token})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/qr/scan", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("scan code=%d body=%s", w.Code, w.Body.String())
	}

	// 3. Another user cannot confirm alice's scanned QR
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/qr/confirm", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User", "bob")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for bob confirming alice qr, got %d", w.Code)
	}

	// 4. Alice confirms -> status exposes exchange_ticket
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/qr/confirm", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm code=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/qr/status", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	var statusResp struct {
		Data struct {
			Status string `json:"status"`
			Ticket string `json:"exchange_ticket"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.Data.Status != qrStatusConfirmed || !isValidQRToken(statusResp.Data.Ticket) {
		t.Fatalf("unexpected confirmed status: %+v", statusResp.Data)
	}

	// 5. GetDel consumes ticket once
	sess, found, _ := currentQRLoginStore().GetDel(t.Context(), token)
	if !found || sess.ExchangeTicket != statusResp.Data.Ticket {
		t.Fatalf("GetDel did not return confirmed session")
	}
	if _, foundAgain, _ := currentQRLoginStore().GetDel(t.Context(), token); foundAgain {
		t.Fatal("ticket was replayable after GetDel")
	}
}
