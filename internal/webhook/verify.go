package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

// VerifyGitHubSignature validates X-Hub-Signature-256 ("sha256=<hex>") against raw request body bytes.
func VerifyGitHubSignature(secret string, body []byte, sigHeader string) bool {
	if secret == "" || !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	providedHex := strings.TrimPrefix(sigHeader, "sha256=")
	providedMAC, err := hex.DecodeString(providedHex)
	if err != nil {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expectedMAC := mac.Sum(nil)
	return hmac.Equal(providedMAC, expectedMAC)
}

// VerifyGitLabToken validates X-Gitlab-Token using constant-time comparison.
func VerifyGitLabToken(expectedSecret, tokenHeader string) bool {
	if expectedSecret == "" || tokenHeader == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expectedSecret), []byte(tokenHeader)) == 1
}
