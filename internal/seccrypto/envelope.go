package seccrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	HeaderEncrypted  = "X-FXZ-Encrypted"
	HeaderValueAESV1 = "aes-256-gcm-v1"
	ContentTypeEnc   = "application/vnd.fxz-enc+json"
	maxClockSkewSec  = 90
)

// Envelope is the wire format for AES-256-GCM encrypted internal IPC payloads.
type Envelope struct {
	Version int    `json:"v"`
	TS      int64  `json:"ts"`
	Nonce   string `json:"n"`  // base64 12-byte GCM nonce
	Cipher  string `json:"ct"` // base64 ciphertext + 16-byte GCM tag
}

// ReplayGuard prevents replay of intercepted encrypted envelopes within the clock skew window.
type ReplayGuard struct {
	mu   sync.Mutex
	seen map[string]int64
}

func NewReplayGuard() *ReplayGuard {
	return &ReplayGuard{seen: make(map[string]int64)}
}

const maxReplayGuardEntries = 4096

func (g *ReplayGuard) isSeen(nonceB64 string, now int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now - maxClockSkewSec*2
	for k, ts := range g.seen {
		if ts < cutoff {
			delete(g.seen, k)
		}
	}
	_, exists := g.seen[nonceB64]
	return exists
}

func (g *ReplayGuard) CheckAndRecord(nonceB64 string, now int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now - maxClockSkewSec*2
	for k, ts := range g.seen {
		if ts < cutoff {
			delete(g.seen, k)
		}
	}
	if _, exists := g.seen[nonceB64]; exists {
		return false
	}
	if len(g.seen) >= maxReplayGuardEntries {
		var oldestKey string
		var oldestTS int64
		for k, ts := range g.seen {
			if oldestKey == "" || ts < oldestTS {
				oldestKey = k
				oldestTS = ts
			}
		}
		if oldestKey != "" {
			delete(g.seen, oldestKey)
		}
	}
	g.seen[nonceB64] = now
	return true
}

// LoadOrCreateKey reads a 32-byte key (hex or raw) from path, or creates a new 0600 key if createIfMissing is true.
func LoadOrCreateKey(path string, createIfMissing bool) ([]byte, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("ipc key path is empty")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) && createIfMissing {
			key := make([]byte, 32)
			if _, rErr := rand.Read(key); rErr != nil {
				return nil, rErr
			}
			if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
				return nil, mkErr
			}
			if wErr := os.WriteFile(path, []byte(hex.EncodeToString(key)+"\n"), 0o600); wErr != nil {
				return nil, wErr
			}
			return key, nil
		}
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	sum := sha256.Sum256([]byte(trimmed))
	return sum[:], nil
}

// Seal encrypts plaintext JSON bytes into an authenticated AES-256-GCM Envelope (binding version + timestamp in AAD).
func Seal(key, plaintext []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("expected 32-byte AES-256 key, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ts := time.Now().Unix()
	aad := []byte(fmt.Sprintf("fxz-ipc-v1:%d", ts))
	ct := gcm.Seal(nil, nonce, plaintext, aad)
	env := Envelope{
		Version: 1,
		TS:      ts,
		Nonce:   base64.StdEncoding.EncodeToString(nonce),
		Cipher:  base64.StdEncoding.EncodeToString(ct),
	}
	return json.Marshal(env)
}

// Open verifies freshness, anti-replay, and GCM authentication tag, returning the decrypted plaintext.
func Open(key, envelopeJSON []byte, guard *ReplayGuard) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("expected 32-byte AES-256 key, got %d", len(key))
	}
	var env Envelope
	if err := json.Unmarshal(envelopeJSON, &env); err != nil {
		return nil, fmt.Errorf("invalid encrypted envelope: %w", err)
	}
	if env.Version != 1 {
		return nil, fmt.Errorf("unsupported envelope version %d", env.Version)
	}
	now := time.Now().Unix()
	if math.Abs(float64(now-env.TS)) > maxClockSkewSec {
		return nil, errors.New("encrypted envelope expired or clock skew too large")
	}
	if guard != nil && guard.isSeen(env.Nonce, now) {
		return nil, errors.New("replayed encrypted envelope rejected")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, errors.New("invalid nonce encoding")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Cipher)
	if err != nil {
		return nil, errors.New("invalid ciphertext encoding")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("invalid GCM nonce size")
	}
	aad := []byte(fmt.Sprintf("fxz-ipc-v1:%d", env.TS))
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, errors.New("encrypted envelope authentication failed")
	}
	if guard != nil && !guard.CheckAndRecord(env.Nonce, now) {
		return nil, errors.New("replayed encrypted envelope rejected")
	}
	return plain, nil
}

// EncryptBytes encrypts arbitrary bytes at rest (nonce || ciphertext) with AES-256-GCM.
func EncryptBytes(key, plaintext []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("expected 32-byte AES-256 key, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, []byte("fxz-atrest-v1")), nil
}

// DecryptBytes decrypts bytes encrypted by EncryptBytes.
func DecryptBytes(key, blob []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("expected 32-byte AES-256 key, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(blob) < ns+gcm.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, blob[:ns], blob[ns:], []byte("fxz-atrest-v1"))
}

var (
	secretTokenRe = regexp.MustCompile(`(gsk_[A-Za-z0-9]{12,}|sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{12,}|gho_[A-Za-z0-9]{12,}|GOCSPX-[A-Za-z0-9_-]{8,}|ATATT3[A-Za-z0-9_=:-]{12,}|Bearer\s+[A-Za-z0-9._-]{16,})`)
	pinOTPRe      = regexp.MustCompile(`(?i)\b(mã\s*pin|ma\s*pin|pin|otp|mã\s*xác\s*thực|mật\s*khẩu|password)\s*(là|la|:|=|của\s*tôi\s*là)?\s*([0-9][0-9\s-]{4,10}[0-9])`)
	sixDigitRe    = regexp.MustCompile(`\b\d{6}\b`)
)

// RedactSensitiveText masks PINs, OTPs, API keys, and tokens before writing to Discord transcripts or logs.
func RedactSensitiveText(s string) string {
	out := secretTokenRe.ReplaceAllString(s, "[REDACTED-TOKEN]")
	out = pinOTPRe.ReplaceAllString(out, "$1 [ĐÃ ẨN BẢO MẬT]")
	lower := strings.ToLower(out)
	if strings.Contains(lower, "pin") || strings.Contains(lower, "otp") || strings.Contains(lower, "mã") || strings.Contains(lower, "xác thực") {
		out = sixDigitRe.ReplaceAllString(out, "******")
	}
	return out
}
