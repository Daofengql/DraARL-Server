package captcha

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultGeetestValidateEndpoint = "https://gcaptcha4.geetest.com/validate"

var (
	// ErrInvalidGeetestProof indicates a malformed GeeTest v4 client proof payload.
	ErrInvalidGeetestProof = errors.New("invalid geetest proof")
	// ErrGeetestUnavailable indicates the upstream GeeTest verification service failed or timed out.
	ErrGeetestUnavailable = errors.New("geetest unavailable")

	geetestHexIDPattern = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)

	geetestVerifierMu sync.RWMutex
	defaultGeetest    = NewGeetestVerifier(defaultGeetestValidateEndpoint, nil)
)

// GeetestProof holds the validation fields returned by the GeeTest v4 Web SDK.
type GeetestProof struct {
	LotNumber     string `json:"lot_number"`
	CaptchaOutput string `json:"captcha_output"`
	PassToken     string `json:"pass_token"`
	GenTime       string `json:"gen_time"`
}

// IsValidGeetestID reports whether id matches the 32-character hexadecimal format used by GeeTest v4.
func IsValidGeetestID(id string) bool {
	return geetestHexIDPattern.MatchString(id)
}

// ParseGeetestProof validates and parses a JSON-encoded GeeTest v4 client validation result.
func ParseGeetestProof(token string) (GeetestProof, error) {
	var p GeetestProof
	if len(token) == 0 || len(token) > 8192 {
		return p, ErrInvalidGeetestProof
	}
	if err := json.Unmarshal([]byte(token), &p); err != nil {
		return p, ErrInvalidGeetestProof
	}
	if !IsValidGeetestID(p.LotNumber) ||
		p.CaptchaOutput == "" || len(p.CaptchaOutput) > 4096 ||
		p.PassToken == "" || len(p.PassToken) > 1024 ||
		len(p.GenTime) == 0 || len(p.GenTime) > 20 {
		return p, ErrInvalidGeetestProof
	}
	stamp, err := strconv.ParseInt(p.GenTime, 10, 64)
	if err != nil || stamp <= 0 || strings.ContainsAny(p.CaptchaOutput+p.PassToken+p.GenTime, "\x00\r\n") {
		return p, ErrInvalidGeetestProof
	}
	return p, nil
}

// IsGeetestProofFresh reports whether proof.GenTime falls within maxSkew of now.
func IsGeetestProofFresh(proof GeetestProof, now time.Time, maxSkew time.Duration) bool {
	stamp, err := strconv.ParseInt(proof.GenTime, 10, 64)
	if err != nil || stamp <= 0 || maxSkew <= 0 {
		return false
	}
	diff := now.Unix() - stamp
	if diff < 0 {
		diff = -diff
	}
	return diff <= int64(maxSkew/time.Second)
}

// GeetestVerifier verifies GeeTest v4 proofs against the documented HMAC-SHA256 HTTPS endpoint.
type GeetestVerifier struct {
	endpoint string
	client   *http.Client
}

// NewGeetestVerifier constructs a verifier with strict timeouts and redirect rejection.
func NewGeetestVerifier(endpoint string, client *http.Client) *GeetestVerifier {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = defaultGeetestValidateEndpoint
	}
	if client == nil {
		client = &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &GeetestVerifier{
		endpoint: endpoint,
		client:   client,
	}
}

// Verify checks proof with GeeTest v4 using HMAC-SHA256(lot_number, captchaKey).
// Network, status, redirect, and decode errors fail closed with ErrGeetestUnavailable.
func (v *GeetestVerifier) Verify(ctx context.Context, captchaID, captchaKey string, proof GeetestProof) (bool, error) {
	if !IsValidGeetestID(captchaID) || captchaKey == "" || !IsValidGeetestID(proof.LotNumber) {
		return false, ErrInvalidGeetestProof
	}
	mac := hmac.New(sha256.New, []byte(captchaKey))
	_, _ = mac.Write([]byte(proof.LotNumber))
	form := url.Values{
		"lot_number":     {proof.LotNumber},
		"captcha_output": {proof.CaptchaOutput},
		"pass_token":     {proof.PassToken},
		"gen_time":       {proof.GenTime},
		"sign_token":     {hex.EncodeToString(mac.Sum(nil))},
	}
	target := v.endpoint + "?" + url.Values{"captcha_id": {captchaID}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return false, ErrGeetestUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := v.client.Do(req)
	if err != nil {
		return false, ErrGeetestUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, ErrGeetestUnavailable
	}
	var result struct {
		Result      string `json:"result"`
		CaptchaArgs struct {
			LotNumber string `json:"lot_number"`
		} `json:"captcha_args"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result); err != nil {
		return false, ErrGeetestUnavailable
	}
	ok := result.Result == "success" && (result.CaptchaArgs.LotNumber == "" || strings.EqualFold(result.CaptchaArgs.LotNumber, proof.LotNumber))
	return ok, nil
}

// VerifyGeetestV4 verifies a proof using the active package-level GeeTest verifier.
func VerifyGeetestV4(ctx context.Context, captchaID, captchaKey string, proof GeetestProof) (bool, error) {
	geetestVerifierMu.RLock()
	v := defaultGeetest
	geetestVerifierMu.RUnlock()
	if v == nil {
		v = NewGeetestVerifier(defaultGeetestValidateEndpoint, nil)
	}
	return v.Verify(ctx, captchaID, captchaKey, proof)
}

// SetGeetestVerifierForTest swaps the package-level GeeTest verifier and returns a restore function.
func SetGeetestVerifierForTest(v *GeetestVerifier) func() {
	geetestVerifierMu.Lock()
	prev := defaultGeetest
	defaultGeetest = v
	geetestVerifierMu.Unlock()
	return func() {
		geetestVerifierMu.Lock()
		defaultGeetest = prev
		geetestVerifierMu.Unlock()
	}
}
