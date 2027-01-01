package captcha

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsValidGeetestID(t *testing.T) {
	for _, id := range []string{
		"0123456789abcdef0123456789abcdef",
		"ABCDEF0123456789ABCDEF0123456789",
	} {
		if !IsValidGeetestID(id) {
			t.Fatalf("expected %q to be valid", id)
		}
	}
	for _, id := range []string{
		"",
		"short",
		"0123456789abcdef0123456789abcdeg",
		"0123456789abcdef0123456789abcdef0",
	} {
		if IsValidGeetestID(id) {
			t.Fatalf("expected %q to be invalid", id)
		}
	}
}

func TestParseGeetestProof(t *testing.T) {
	validJSON, _ := json.Marshal(GeetestProof{
		LotNumber:     "aabbccddeeff00112233445566778899",
		CaptchaOutput: "output-val",
		PassToken:     "pass-val",
		GenTime:       "1700000000",
	})
	p, err := ParseGeetestProof(string(validJSON))
	if err != nil {
		t.Fatalf("expected valid proof, got err=%v", err)
	}
	if p.LotNumber != "aabbccddeeff00112233445566778899" || p.GenTime != "1700000000" {
		t.Fatalf("unexpected parsed proof: %+v", p)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"oversized", strings.Repeat("a", 8193)},
		{"bad json", "{not-json"},
		{"bad lot number", `{"lot_number":"xyz","captcha_output":"a","pass_token":"b","gen_time":"123"}`},
		{"zero gen_time", `{"lot_number":"aabbccddeeff00112233445566778899","captcha_output":"a","pass_token":"b","gen_time":"0"}`},
		{"negative gen_time", `{"lot_number":"aabbccddeeff00112233445566778899","captcha_output":"a","pass_token":"b","gen_time":"-1"}`},
		{"control char crlf", `{"lot_number":"aabbccddeeff00112233445566778899","captcha_output":"a\nb","pass_token":"b","gen_time":"123"}`},
		{"control char nul", `{"lot_number":"aabbccddeeff00112233445566778899","captcha_output":"a","pass_token":"b\u0000c","gen_time":"123"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseGeetestProof(tc.raw); !errors.Is(err, ErrInvalidGeetestProof) {
				t.Fatalf("expected ErrInvalidGeetestProof, got %v", err)
			}
		})
	}
}

func TestIsGeetestProofFresh(t *testing.T) {
	now := time.Unix(1800000000, 0)
	if !IsGeetestProofFresh(GeetestProof{GenTime: "1799999500"}, now, 10*time.Minute) {
		t.Fatal("expected proof 500s old to be fresh")
	}
	if IsGeetestProofFresh(GeetestProof{GenTime: "1799999300"}, now, 10*time.Minute) {
		t.Fatal("expected proof 700s old to be stale")
	}
	if IsGeetestProofFresh(GeetestProof{GenTime: "1800000700"}, now, 10*time.Minute) {
		t.Fatal("expected proof 700s in future to be stale")
	}
	if IsGeetestProofFresh(GeetestProof{GenTime: "invalid"}, now, 10*time.Minute) {
		t.Fatal("expected non-numeric gen_time to be rejected")
	}
}

func TestGeetestVerifierVerify(t *testing.T) {
	const testID = "0123456789abcdef0123456789abcdef"
	const testKey = "my-geetest-secret-key"
	proof := GeetestProof{
		LotNumber:     "aabbccddeeff00112233445566778899",
		CaptchaOutput: "out-123",
		PassToken:     "pass-456",
		GenTime:       "1700000000",
	}

	mac := hmac.New(sha256.New, []byte(testKey))
	_, _ = mac.Write([]byte(proof.LotNumber))
	expectedSig := hex.EncodeToString(mac.Sum(nil))

	t.Run("success validates hmac and query param", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("expected POST, got %s", r.Method)
			}
			if got := r.URL.Query().Get("captcha_id"); got != testID {
				t.Errorf("unexpected captcha_id query param: %q", got)
			}
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form: %v", err)
			}
			if got := r.PostForm.Get("sign_token"); got != expectedSig {
				t.Errorf("expected sign_token=%s, got %s", expectedSig, got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","captcha_args":{"lot_number":"aabbccddeeff00112233445566778899"}}`))
		}))
		defer srv.Close()

		v := NewGeetestVerifier(srv.URL, srv.Client())
		ok, err := v.Verify(context.Background(), testID, testKey, proof)
		if err != nil || !ok {
			t.Fatalf("expected true, nil; got %v, %v", ok, err)
		}
	})

	t.Run("mismatched lot_number rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"result":"success","captcha_args":{"lot_number":"00000000000000000000000000000000"}}`))
		}))
		defer srv.Close()

		v := NewGeetestVerifier(srv.URL, srv.Client())
		ok, err := v.Verify(context.Background(), testID, testKey, proof)
		if err != nil || ok {
			t.Fatalf("expected false, nil; got %v, %v", ok, err)
		}
	})

	t.Run("fail result rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"result":"fail"}`))
		}))
		defer srv.Close()

		v := NewGeetestVerifier(srv.URL, srv.Client())
		ok, err := v.Verify(context.Background(), testID, testKey, proof)
		if err != nil || ok {
			t.Fatalf("expected false, nil; got %v, %v", ok, err)
		}
	})

	t.Run("http 500 fails closed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		v := NewGeetestVerifier(srv.URL, srv.Client())
		ok, err := v.Verify(context.Background(), testID, testKey, proof)
		if ok || !errors.Is(err, ErrGeetestUnavailable) {
			t.Fatalf("expected false, ErrGeetestUnavailable; got %v, %v", ok, err)
		}
	})

	t.Run("redirect fails closed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://example.invalid")
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()

		v := NewGeetestVerifier(srv.URL, nil)
		ok, err := v.Verify(context.Background(), testID, testKey, proof)
		if ok || !errors.Is(err, ErrGeetestUnavailable) {
			t.Fatalf("expected false, ErrGeetestUnavailable; got %v, %v", ok, err)
		}
	})
}

func TestMemoryVendorStoreLifecycle(t *testing.T) {
	store := newMemoryVendorStore()
	ctx := context.Background()

	if err := store.IssueChallenge(ctx, "gt.1.abc", "1.2.3.4", time.Minute); err != nil {
		t.Fatal(err)
	}
	// Wrong IP consumes and fails.
	ok, err := store.ConsumeChallenge(ctx, "gt.1.abc", "9.9.9.9")
	if err != nil || ok {
		t.Fatalf("expected wrong IP to fail, got %v, %v", ok, err)
	}
	// Re-using after failed consume fails.
	ok, err = store.ConsumeChallenge(ctx, "gt.1.abc", "1.2.3.4")
	if err != nil || ok {
		t.Fatalf("expected single-use challenge to be deleted, got %v, %v", ok, err)
	}

	// Ticket replay guard.
	claimed, err := store.ClaimTicket(ctx, "geetest", "lot123", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("first claim should succeed, got %v, %v", claimed, err)
	}
	claimed, err = store.ClaimTicket(ctx, "geetest", "lot123", time.Minute)
	if err != nil || claimed {
		t.Fatalf("second claim should fail, got %v, %v", claimed, err)
	}

	// Proof single-use, IP-bound, and expiry.
	if err := store.StoreProof(ctx, "gt.1.p1", "code1", "10.0.0.1", time.Minute); err != nil {
		t.Fatal(err)
	}
	ok, err = store.ConsumeProof(ctx, "gt.1.p1", "code1", "10.0.0.1")
	if err != nil || !ok {
		t.Fatalf("expected proof to succeed, got %v, %v", ok, err)
	}
	ok, err = store.ConsumeProof(ctx, "gt.1.p1", "code1", "10.0.0.1")
	if err != nil || ok {
		t.Fatalf("expected second consume to fail, got %v, %v", ok, err)
	}

	if err := store.StoreProof(ctx, "gt.1.exp", "code2", "10.0.0.1", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	ok, err = store.ConsumeProof(ctx, "gt.1.exp", "code2", "10.0.0.1")
	if err != nil || ok {
		t.Fatalf("expected expired proof to fail, got %v, %v", ok, err)
	}
}
