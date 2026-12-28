package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTOTPGenerateVerifyAndBackupCodes(t *testing.T) {
	secret, err := generateTOTPSecret()
	if err != nil {
		t.Fatalf("generateTOTPSecret: %v", err)
	}
	if len(secret) < 20 {
		t.Fatalf("secret too short: %q", secret)
	}
	now := time.Unix(1700000000, 0)
	code, err := totpCodeAt(secret, now)
	if err != nil || len(code) != 6 {
		t.Fatalf("totpCodeAt: %q %v", code, err)
	}
	if !verifyTOTPCode(secret, code, now) {
		t.Fatal("expected current TOTP code to verify")
	}
	if !verifyTOTPCode(secret, code, now.Add(25*time.Second)) {
		t.Fatal("expected TOTP code within +1 step drift to verify")
	}
	if verifyTOTPCode(secret, "000000", now) && code != "000000" {
		t.Fatal("expected wrong TOTP code to fail")
	}
	uri := buildTOTPURI("Lunaris", "alice@example.com", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret="+secret) || !strings.Contains(uri, "issuer=Lunaris") {
		t.Fatalf("unexpected URI: %s", uri)
	}
	plain, hashes, err := generateBackupCodes(8)
	if err != nil || len(plain) != 8 || len(hashes) != 8 {
		t.Fatalf("generateBackupCodes: len=%d/%d err=%v", len(plain), len(hashes), err)
	}
	if hashBackupCode(plain[0]) != hashes[0] {
		t.Fatal("backup code hash mismatch")
	}
	if hashBackupCode(strings.ToLower(strings.ReplaceAll(plain[0], "-", ""))) != hashes[0] {
		t.Fatal("backup code normalization failed")
	}
}

func TestVerifyCaptchaAliyunAndTencent(t *testing.T) {
	var aliyunSeenAuth, tencentSeenAuth string
	aliyunSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aliyunSeenAuth = r.Header.Get("Authorization")
		if r.Header.Get("x-acs-action") != "VerifyIntelligentCaptcha" {
			http.Error(w, "bad action", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Success": true,
			"Result":  map[string]any{"VerifyResult": r.URL.Query().Get("CaptchaVerifyParam") == "good-aliyun"},
		})
	}))
	defer aliyunSrv.Close()

	tencentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tencentSeenAuth = r.Header.Get("Authorization")
		if r.Header.Get("X-TC-Action") != "DescribeCaptchaResult" {
			http.Error(w, "bad action", 400)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		code := 100
		if body["Ticket"] == "good-ticket" && body["Randstr"] == "@abc" {
			code = 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Response": map[string]any{"CaptchaCode": code, "CaptchaMsg": "OK"},
		})
	}))
	defer tencentSrv.Close()

	oldAli, oldTen := aliyunCaptchaEndpoint, tencentCaptchaEndpoint
	aliyunCaptchaEndpoint, tencentCaptchaEndpoint = aliyunSrv.URL, tencentSrv.URL
	defer func() { aliyunCaptchaEndpoint, tencentCaptchaEndpoint = oldAli, oldTen }()

	s := &Server{AllowPrivateNet: true}
	ctx := context.Background()

	if got := s.verifyCaptcha(ctx, "aliyun", "ak-id:ak-secret", "good-aliyun", "1.2.3.4", "prefix:scene-1"); got != tsPass {
		t.Fatalf("aliyun good token got=%v", got)
	}
	if !strings.HasPrefix(aliyunSeenAuth, "ACS3-HMAC-SHA256 ") {
		t.Fatalf("missing ACS3 signature: %q", aliyunSeenAuth)
	}
	if got := s.verifyCaptcha(ctx, "aliyun", "ak-id:ak-secret", "bad-aliyun", "1.2.3.4", "prefix:scene-1"); got != tsFail {
		t.Fatalf("aliyun bad token got=%v", got)
	}

	goodTen := `{"ticket":"good-ticket","randstr":"@abc"}`
	if got := s.verifyCaptcha(ctx, "tencent", "sid:skey:appsec", goodTen, "1.2.3.4", "1900000001"); got != tsPass {
		t.Fatalf("tencent good token got=%v", got)
	}
	if !strings.HasPrefix(tencentSeenAuth, "TC3-HMAC-SHA256 ") {
		t.Fatalf("missing TC3 signature: %q", tencentSeenAuth)
	}
	badTen := `{"ticket":"bad-ticket","randstr":"@abc"}`
	if got := s.verifyCaptcha(ctx, "tencent", "sid:skey:appsec", badTen, "1.2.3.4", "1900000001"); got != tsFail {
		t.Fatalf("tencent bad token got=%v", got)
	}
}
