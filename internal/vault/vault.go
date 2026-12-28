package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iterations = 100000
	sessionTTL       = 30 * 24 * time.Hour
	maxFailedPIN     = 5
	pinLockDuration  = 15 * time.Minute
)

var (
	ErrInvalidPIN    = errors.New("mã PIN phải gồm đúng 6 chữ số")
	ErrPINNotSet     = errors.New("chưa thiết lập mã PIN Root; hãy dùng lệnh /np-set-pin")
	ErrPINLocked     = errors.New("mã PIN tạm khóa do nhập sai nhiều lần")
	ErrPINRequired   = errors.New("không có quyền Root: phiên 30 ngày chưa mở hoặc hết hạn, vui lòng chạy /np-unlock hoặc nhập PIN 6 số")
	ErrWrongPIN      = errors.New("mã PIN hoặc mã reset không đúng")
	ErrVaultNotFound = errors.New("không tìm thấy tài khoản trong vault")
)

// RootPINConfig holds hashed 6-digit Root PIN state and active 30-day Discord user sessions.
type RootPINConfig struct {
	SaltHex        string            `json:"salt_hex"`
	HashHex        string            `json:"hash_hex"`
	FailedAttempts int               `json:"failed_attempts"`
	LockedUntil    string            `json:"locked_until,omitempty"`
	Sessions       map[string]string `json:"sessions,omitempty"` // discordUserID -> RFC3339 expiry
	UpdatedAt      string            `json:"updated_at,omitempty"`
}

// MemoAccount stores encrypted MemoStack credentials or passwordless local_jwt binding.
type MemoAccount struct {
	Alias     string `json:"alias"`
	Email     string `json:"email"`
	Password  string `json:"password,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	AuthMode  string `json:"auth_mode,omitempty"` // "password" (default) or "local_jwt"
	BaseURL   string `json:"base_url"`
	IsDefault bool   `json:"is_default"`
	AddedAt   string `json:"added_at"`
}

// MemoAccountInfo is the redacted public metadata returned to callers/LLM.
type MemoAccountInfo struct {
	Alias     string `json:"alias"`
	Email     string `json:"email"`
	AuthMode  string `json:"auth_mode,omitempty"`
	BaseURL   string `json:"base_url"`
	IsDefault bool   `json:"is_default"`
	AddedAt   string `json:"added_at"`
}

// WaveLinkAccount stores encrypted WaveLink login credentials.
type WaveLinkAccount struct {
	Username string `json:"username"`
	Password string `json:"password"`
	BaseURL  string `json:"base_url"`
	AddedAt  string `json:"added_at"`
}

// YouTubeOAuth stores encrypted Google OAuth 2.0 credentials for youtube.readonly.
type YouTubeOAuth struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	AccountLabel string `json:"account_label"`
	ConnectedAt  string `json:"connected_at"`
}

// GoogleWorkspaceOAuth stores encrypted Google OAuth 2.0 credentials for Gmail, Calendar & YouTube.
type GoogleWorkspaceOAuth struct {
	ClientID      string   `json:"client_id"`
	ClientSecret  string   `json:"client_secret"`
	RefreshToken  string   `json:"refresh_token"`
	TokenClientID string   `json:"token_client_id,omitempty"`
	Email         string   `json:"email"`
	Scopes        []string `json:"scopes,omitempty"`
	ConnectedAt   string   `json:"connected_at"`
}

// GoogleRefreshTokenEntry pairs a stored Google refresh token with the OAuth Client ID that minted it.
type GoogleRefreshTokenEntry struct {
	Token    string
	ClientID string
}

type vaultPayload struct {
	RootPIN             RootPINConfig                `json:"root_pin"`
	Memo                []MemoAccount                `json:"memo_accounts,omitempty"`
	WaveLink            *WaveLinkAccount             `json:"wavelink,omitempty"`
	YouTube             *YouTubeOAuth                `json:"youtube,omitempty"`
	YouTubeAccounts     map[string]YouTubeOAuth      `json:"youtube_accounts,omitempty"`
	GoogleWorkspace     *GoogleWorkspaceOAuth        `json:"google_workspace,omitempty"`
	Cloudreve           *CloudreveAccount            `json:"cloudreve,omitempty"`
	GroqAPIKey          string                       `json:"groq_api_key,omitempty"`
	BackupAgePrivateKey string                       `json:"backup_age_private_key,omitempty"`
	OTPChallenges       map[string]OTPChallenge      `json:"otp_challenges,omitempty"`
	OTPLockedUntil      string                       `json:"otp_locked_until,omitempty"`
	SensitiveApprovals  map[string]SensitiveApproval `json:"sensitive_approvals,omitempty"`
}

// Vault provides AES-256-GCM encrypted storage on disk for sensitive user credentials and Root PIN sessions.
type Vault struct {
	mu      sync.Mutex
	dir     string
	nowFunc func() time.Time
}

// Open constructs a Vault backed by dir (creating dir with 0700 and generating master.key if absent).
func Open(dir string) (*Vault, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "/opt/harness-agent/secrets"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create vault dir %s: %w", dir, err)
	}
	v := &Vault{dir: dir, nowFunc: time.Now}
	if _, err := v.ensureMasterKey(); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *Vault) masterKeyPath() string { return filepath.Join(v.dir, "master.key") }
func (v *Vault) vaultFilePath() string { return filepath.Join(v.dir, "vault.enc") }

func (v *Vault) ensureMasterKey() ([]byte, error) {
	p := v.masterKeyPath()
	raw, err := os.ReadFile(p)
	if err == nil {
		decoded, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("invalid master key in %s", p)
		}
		return decoded, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read master key: %w", err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	if err := writeAtomic(p, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func (v *Vault) loadLocked() (vaultPayload, []byte, error) {
	key, err := v.ensureMasterKey()
	if err != nil {
		return vaultPayload{}, nil, err
	}
	raw, err := os.ReadFile(v.vaultFilePath())
	if os.IsNotExist(err) {
		return vaultPayload{}, key, nil
	}
	if err != nil {
		return vaultPayload{}, nil, fmt.Errorf("read vault: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return vaultPayload{}, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return vaultPayload{}, nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return vaultPayload{}, nil, fmt.Errorf("corrupted vault ciphertext")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return vaultPayload{}, nil, fmt.Errorf("decrypt vault: %w", err)
	}
	var payload vaultPayload
	if err := json.Unmarshal(pt, &payload); err != nil {
		return vaultPayload{}, nil, fmt.Errorf("decode vault json: %w", err)
	}
	return payload, key, nil
}

func (v *Vault) saveLocked(payload vaultPayload, key []byte) error {
	pt, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode vault json: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	ct := gcm.Seal(nonce, nonce, pt, nil)
	return writeAtomic(v.vaultFilePath(), ct, 0o600)
}

func isSixDigitPIN(pin string) bool {
	if len(pin) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	dk, err := pbkdf2.Key(sha256.New, string(password), salt, iter, keyLen)
	if err != nil {
		return nil
	}
	return dk
}

func hashPIN(pin string, salt []byte) string {
	return hex.EncodeToString(pbkdf2SHA256([]byte(pin), salt, pbkdf2Iterations, 32))
}

func verifyPINHash(pin string, cfg RootPINConfig) bool {
	salt, err := hex.DecodeString(cfg.SaltHex)
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := hex.DecodeString(cfg.HashHex)
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := pbkdf2SHA256([]byte(pin), salt, pbkdf2Iterations, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func (v *Vault) lockWithFile() (func(), error) {
	v.mu.Lock()
	unlockFile, err := v.acquireFileLock()
	if err != nil {
		v.mu.Unlock()
		return nil, fmt.Errorf("acquire vault lock: %w", err)
	}
	return func() {
		unlockFile()
		v.mu.Unlock()
	}, nil
}

// HasRootPIN returns true if a 6-digit Root PIN has been configured.
func (v *Vault) HasRootPIN() (bool, error) {
	unlock, err := v.lockWithFile()
	if err != nil {
		return false, err
	}
	defer unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return false, err
	}
	return p.RootPIN.HashHex != "", nil
}

// SetRootPIN sets or rotates the 6-digit Root PIN. If a PIN is already set, either oldPIN or a valid resetKey is required.
func (v *Vault) SetRootPIN(oldPIN, newPIN, resetKey, expectedResetKey string) error {
	newPIN = strings.TrimSpace(newPIN)
	if !isSixDigitPIN(newPIN) {
		return ErrInvalidPIN
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}

	now := v.nowFunc().UTC()
	if p.RootPIN.HashHex != "" {
		if p.RootPIN.LockedUntil != "" {
			if until, err := time.Parse(time.RFC3339, p.RootPIN.LockedUntil); err == nil && now.Before(until) {
				return fmt.Errorf("%w (thử lại sau %s)", ErrPINLocked, until.Local().Format("15:04"))
			}
			p.RootPIN.LockedUntil = ""
		}
		resetOK := expectedResetKey != "" && resetKey != "" &&
			subtle.ConstantTimeCompare([]byte(strings.TrimSpace(resetKey)), []byte(strings.TrimSpace(expectedResetKey))) == 1
		if !resetOK && !verifyPINHash(strings.TrimSpace(oldPIN), p.RootPIN) {
			p.RootPIN.FailedAttempts++
			if p.RootPIN.FailedAttempts >= maxFailedPIN {
				p.RootPIN.LockedUntil = now.Add(pinLockDuration).Format(time.RFC3339)
				p.RootPIN.FailedAttempts = 0
			}
			_ = v.saveLocked(p, key)
			return ErrWrongPIN
		}
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	p.RootPIN.SaltHex = hex.EncodeToString(salt)
	p.RootPIN.HashHex = hashPIN(newPIN, salt)
	p.RootPIN.FailedAttempts = 0
	p.RootPIN.LockedUntil = ""
	p.RootPIN.Sessions = make(map[string]string) // invalidate old sessions on PIN change/reset
	p.RootPIN.UpdatedAt = now.Format(time.RFC3339)
	return v.saveLocked(p, key)
}

// UnlockRootPIN verifies the 6-digit PIN and activates a 30-day Root session for userID.
func (v *Vault) UnlockRootPIN(userID, pin string) (time.Time, error) {
	userID = strings.TrimSpace(userID)
	pin = strings.TrimSpace(pin)
	if !isSixDigitPIN(pin) {
		return time.Time{}, ErrInvalidPIN
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return time.Time{}, err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return time.Time{}, err
	}
	if p.RootPIN.HashHex == "" {
		return time.Time{}, ErrPINNotSet
	}

	now := v.nowFunc().UTC()
	if p.RootPIN.LockedUntil != "" {
		if until, err := time.Parse(time.RFC3339, p.RootPIN.LockedUntil); err == nil && now.Before(until) {
			return time.Time{}, fmt.Errorf("%w (thử lại sau %s)", ErrPINLocked, until.Local().Format("15:04"))
		}
		p.RootPIN.LockedUntil = ""
	}

	if !verifyPINHash(pin, p.RootPIN) {
		p.RootPIN.FailedAttempts++
		if p.RootPIN.FailedAttempts >= maxFailedPIN {
			p.RootPIN.LockedUntil = now.Add(pinLockDuration).Format(time.RFC3339)
			p.RootPIN.FailedAttempts = 0
		}
		_ = v.saveLocked(p, key)
		return time.Time{}, ErrWrongPIN
	}

	p.RootPIN.FailedAttempts = 0
	p.RootPIN.LockedUntil = ""
	if p.RootPIN.Sessions == nil {
		p.RootPIN.Sessions = make(map[string]string)
	}
	expires := now.Add(sessionTTL)
	p.RootPIN.Sessions[userID] = expires.Format(time.RFC3339)
	if err := v.saveLocked(p, key); err != nil {
		return time.Time{}, err
	}
	return expires, nil
}

// LockRootPIN revokes the 30-day Root session for userID (or all users if userID is empty).
func (v *Vault) LockRootPIN(userID string) error {
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if userID == "" {
		p.RootPIN.Sessions = make(map[string]string)
	} else if p.RootPIN.Sessions != nil {
		delete(p.RootPIN.Sessions, userID)
	}
	return v.saveLocked(p, key)
}

// VerifyPINOrSession authorizes privileged operations either via active 30-day session or inline 6-digit PIN.
// When an inline PIN succeeds, it also refreshes the 30-day session for userID.
func (v *Vault) VerifyPINOrSession(userID, inlinePIN string) error {
	userID = strings.TrimSpace(userID)
	inlinePIN = strings.TrimSpace(inlinePIN)
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.RootPIN.HashHex == "" {
		return ErrPINNotSet
	}

	now := v.nowFunc().UTC()
	if inlinePIN != "" {
		if !isSixDigitPIN(inlinePIN) {
			return ErrWrongPIN
		}
		if p.RootPIN.LockedUntil != "" {
			if until, err := time.Parse(time.RFC3339, p.RootPIN.LockedUntil); err == nil && now.Before(until) {
				return ErrPINLocked
			}
		}
		if !verifyPINHash(inlinePIN, p.RootPIN) {
			p.RootPIN.FailedAttempts++
			if p.RootPIN.FailedAttempts >= maxFailedPIN {
				p.RootPIN.LockedUntil = now.Add(pinLockDuration).Format(time.RFC3339)
				p.RootPIN.FailedAttempts = 0
			}
			_ = v.saveLocked(p, key)
			return ErrWrongPIN
		}
		p.RootPIN.FailedAttempts = 0
		p.RootPIN.LockedUntil = ""
		if p.RootPIN.Sessions == nil {
			p.RootPIN.Sessions = make(map[string]string)
		}
		if userID != "" {
			p.RootPIN.Sessions[userID] = now.Add(sessionTTL).Format(time.RFC3339)
		}
		return v.saveLocked(p, key)
	}

	if userID != "" && p.RootPIN.Sessions != nil {
		if expStr, ok := p.RootPIN.Sessions[userID]; ok {
			if exp, err := time.Parse(time.RFC3339, expStr); err == nil && now.Before(exp) {
				return nil
			}
			delete(p.RootPIN.Sessions, userID)
			_ = v.saveLocked(p, key)
		}
	}
	return ErrPINRequired
}

// RootSessionExpiry returns the active 30-day expiry timestamp for userID if unlocked.
func (v *Vault) RootSessionExpiry(userID string) (time.Time, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return time.Time{}, false, err
	}
	if p.RootPIN.Sessions == nil {
		return time.Time{}, false, nil
	}
	expStr, ok := p.RootPIN.Sessions[strings.TrimSpace(userID)]
	if !ok {
		return time.Time{}, false, nil
	}
	exp, err := time.Parse(time.RFC3339, expStr)
	if err != nil || !v.nowFunc().UTC().Before(exp) {
		return time.Time{}, false, nil
	}
	return exp, true, nil
}

// UpsertMemoAccount stores or updates a password-authenticated MemoStack account in the encrypted vault.
func (v *Vault) UpsertMemoAccount(alias, email, password, baseURL string, makeDefault bool) error {
	return v.upsertMemoAccountRecord(MemoAccount{
		Alias:    alias,
		Email:    email,
		Password: password,
		AuthMode: "password",
		BaseURL:  baseURL,
	}, makeDefault, true)
}

// UpsertMemoAccountLocalJWT binds a Google/passwordless MemoStack account using its verified Mongo user ID.
func (v *Vault) UpsertMemoAccountLocalJWT(alias, email, userID, baseURL string, makeDefault bool) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("user_id is required for local_jwt account")
	}
	return v.upsertMemoAccountRecord(MemoAccount{
		Alias:    alias,
		Email:    email,
		UserID:   strings.TrimSpace(userID),
		AuthMode: "local_jwt",
		BaseURL:  baseURL,
	}, makeDefault, false)
}

func (v *Vault) upsertMemoAccountRecord(rec MemoAccount, makeDefault, requirePassword bool) error {
	rec.Alias = strings.TrimSpace(rec.Alias)
	rec.Email = strings.TrimSpace(rec.Email)
	rec.BaseURL = strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/")
	if rec.BaseURL == "" {
		rec.BaseURL = "http://127.0.0.1:8088"
	}
	if rec.Alias == "" {
		rec.Alias = rec.Email
	}
	if rec.Alias == "" || rec.Email == "" {
		return fmt.Errorf("alias and email are required")
	}
	if requirePassword && rec.Password == "" {
		return fmt.Errorf("password is required")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if len(p.Memo) == 0 {
		makeDefault = true
	}
	if makeDefault {
		for i := range p.Memo {
			p.Memo[i].IsDefault = false
		}
	}
	nowStr := v.nowFunc().UTC().Format(time.RFC3339)
	rec.AddedAt = nowStr
	rec.IsDefault = makeDefault
	filtered := make([]MemoAccount, 0, len(p.Memo)+1)
	replaced := false
	for _, existing := range p.Memo {
		if strings.EqualFold(existing.Alias, rec.Alias) || strings.EqualFold(existing.Email, rec.Email) {
			if !replaced {
				filtered = append(filtered, rec)
				replaced = true
			}
			continue
		}
		filtered = append(filtered, existing)
	}
	if !replaced {
		filtered = append(filtered, rec)
	}
	p.Memo = filtered
	return v.saveLocked(p, key)
}

// GetMemoAccount returns credentials for the named alias/email or the default account if selector is empty.
func (v *Vault) GetMemoAccount(selector string) (MemoAccount, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return MemoAccount{}, err
	}
	if len(p.Memo) == 0 {
		return MemoAccount{}, ErrVaultNotFound
	}
	sel := strings.TrimSpace(selector)
	if sel != "" {
		for _, a := range p.Memo {
			if strings.EqualFold(a.Alias, sel) || strings.EqualFold(a.Email, sel) {
				return a, nil
			}
		}
		return MemoAccount{}, ErrVaultNotFound
	}
	for _, a := range p.Memo {
		if a.IsDefault {
			return a, nil
		}
	}
	return p.Memo[0], nil
}

// ListMemoAccountsSafe lists configured MemoStack accounts without exposing passwords.
func (v *Vault) ListMemoAccountsSafe() ([]MemoAccountInfo, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]MemoAccountInfo, 0, len(p.Memo))
	for _, a := range p.Memo {
		mode := a.AuthMode
		if mode == "" {
			mode = "password"
		}
		out = append(out, MemoAccountInfo{
			Alias:     a.Alias,
			Email:     a.Email,
			AuthMode:  mode,
			BaseURL:   a.BaseURL,
			IsDefault: a.IsDefault,
			AddedAt:   a.AddedAt,
		})
	}
	return out, nil
}

// SetWaveLinkAccount saves WaveLink backend credentials into the encrypted vault.
func (v *Vault) SetWaveLinkAccount(username, password, baseURL string) error {
	username = strings.TrimSpace(username)
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	if username == "" || password == "" {
		return fmt.Errorf("username and password are required")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	p.WaveLink = &WaveLinkAccount{
		Username: username,
		Password: password,
		BaseURL:  baseURL,
		AddedAt:  v.nowFunc().UTC().Format(time.RFC3339),
	}
	return v.saveLocked(p, key)
}

// GetWaveLinkAccount retrieves WaveLink credentials from the encrypted vault.
func (v *Vault) GetWaveLinkAccount() (*WaveLinkAccount, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	if p.WaveLink == nil {
		return nil, ErrVaultNotFound
	}
	cp := *p.WaveLink
	return &cp, nil
}

// SetYouTubeClient saves Google OAuth client credentials prior to exchanging the auth code.
func (v *Vault) SetYouTubeClient(clientID, clientSecret string) error {
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("client_id and client_secret are required")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.YouTube == nil {
		p.YouTube = &YouTubeOAuth{}
	}
	p.YouTube.ClientID = clientID
	p.YouTube.ClientSecret = clientSecret
	return v.saveLocked(p, key)
}

// SetYouTubeRefreshToken saves the obtained OAuth refresh token and channel label.
func (v *Vault) SetYouTubeRefreshToken(refreshToken, accountLabel string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return fmt.Errorf("refresh_token is required")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.YouTube == nil || p.YouTube.ClientID == "" || p.YouTube.ClientSecret == "" {
		return fmt.Errorf("youtube oauth client not configured")
	}
	p.YouTube.RefreshToken = refreshToken
	p.YouTube.AccountLabel = strings.TrimSpace(accountLabel)
	p.YouTube.ConnectedAt = v.nowFunc().UTC().Format(time.RFC3339)
	return v.saveLocked(p, key)
}

// GetYouTubeOAuth retrieves YouTube OAuth settings, preferring the unified GoogleWorkspace OAuth token when present.
func (v *Vault) GetYouTubeOAuth() (*YouTubeOAuth, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	if p.GoogleWorkspace != nil && strings.TrimSpace(p.GoogleWorkspace.RefreshToken) != "" {
		cid := p.GoogleWorkspace.ClientID
		csec := p.GoogleWorkspace.ClientSecret
		if (cid == "" || csec == "") && p.YouTube != nil {
			if cid == "" {
				cid = p.YouTube.ClientID
			}
			if csec == "" {
				csec = p.YouTube.ClientSecret
			}
		}
		return &YouTubeOAuth{
			ClientID:     cid,
			ClientSecret: csec,
			RefreshToken: p.GoogleWorkspace.RefreshToken,
			AccountLabel: p.GoogleWorkspace.Email,
			ConnectedAt:  p.GoogleWorkspace.ConnectedAt,
		}, nil
	}
	if p.YouTube == nil {
		return nil, ErrVaultNotFound
	}
	cp := *p.YouTube
	return &cp, nil
}

// ListActiveGoogleRefreshTokenEntries returns all distinct non-empty refresh tokens stored in
// GoogleWorkspace or legacy YouTube slots along with the Client ID that minted each token.
func (v *Vault) ListActiveGoogleRefreshTokenEntries() ([]GoogleRefreshTokenEntry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, 2)
	var out []GoogleRefreshTokenEntry
	if p.GoogleWorkspace != nil {
		if tok := strings.TrimSpace(p.GoogleWorkspace.RefreshToken); tok != "" {
			cid := strings.TrimSpace(p.GoogleWorkspace.TokenClientID)
			if cid == "" {
				cid = strings.TrimSpace(p.GoogleWorkspace.ClientID)
			}
			seen[tok] = struct{}{}
			out = append(out, GoogleRefreshTokenEntry{Token: tok, ClientID: cid})
		}
	}
	if p.YouTube != nil {
		if tok := strings.TrimSpace(p.YouTube.RefreshToken); tok != "" {
			if _, ok := seen[tok]; !ok {
				seen[tok] = struct{}{}
				out = append(out, GoogleRefreshTokenEntry{Token: tok, ClientID: strings.TrimSpace(p.YouTube.ClientID)})
			}
		}
	}
	return out, nil
}

// ListActiveGoogleRefreshTokens returns all distinct non-empty refresh tokens stored in GoogleWorkspace or legacy YouTube slots.
func (v *Vault) ListActiveGoogleRefreshTokens() ([]string, error) {
	entries, err := v.ListActiveGoogleRefreshTokenEntries()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Token)
	}
	return out, nil
}

// SetGoogleWorkspaceClient saves Google OAuth client credentials for Gmail, Calendar & YouTube.
func (v *Vault) SetGoogleWorkspaceClient(clientID, clientSecret string) error {
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID == "" || clientSecret == "" {
		return errors.New("client_id và client_secret không được để trống")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.GoogleWorkspace == nil {
		p.GoogleWorkspace = &GoogleWorkspaceOAuth{}
	}
	if strings.TrimSpace(p.GoogleWorkspace.RefreshToken) != "" &&
		strings.TrimSpace(p.GoogleWorkspace.TokenClientID) == "" &&
		strings.TrimSpace(p.GoogleWorkspace.ClientID) != "" {
		p.GoogleWorkspace.TokenClientID = strings.TrimSpace(p.GoogleWorkspace.ClientID)
	}
	p.GoogleWorkspace.ClientID = clientID
	p.GoogleWorkspace.ClientSecret = clientSecret
	return v.saveLocked(p, key)
}

// SetGoogleWorkspaceRefreshToken persists the Google Workspace refresh token and email.
func (v *Vault) SetGoogleWorkspaceRefreshToken(refreshToken, email string) error {
	return v.SetGoogleWorkspaceRefreshTokenWithScopes(refreshToken, email, nil)
}

// SetGoogleWorkspaceRefreshTokenWithScopes persists the unified Google OAuth refresh token, email, and granted scopes,
// migrating legacy YouTube client credentials if needed and clearing the legacy YouTube slot.
func (v *Vault) SetGoogleWorkspaceRefreshTokenWithScopes(refreshToken, email string, scopes []string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return errors.New("refresh_token không được để trống")
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.GoogleWorkspace == nil {
		p.GoogleWorkspace = &GoogleWorkspaceOAuth{}
	}
	if (p.GoogleWorkspace.ClientID == "" || p.GoogleWorkspace.ClientSecret == "") && p.YouTube != nil {
		if p.GoogleWorkspace.ClientID == "" {
			p.GoogleWorkspace.ClientID = p.YouTube.ClientID
		}
		if p.GoogleWorkspace.ClientSecret == "" {
			p.GoogleWorkspace.ClientSecret = p.YouTube.ClientSecret
		}
	}
	p.GoogleWorkspace.RefreshToken = refreshToken
	p.GoogleWorkspace.TokenClientID = strings.TrimSpace(p.GoogleWorkspace.ClientID)
	p.GoogleWorkspace.Email = strings.TrimSpace(email)
	p.GoogleWorkspace.ConnectedAt = v.nowFunc().UTC().Format(time.RFC3339)
	if len(scopes) > 0 {
		cleanScopes := make([]string, 0, len(scopes))
		for _, sc := range scopes {
			if s := strings.TrimSpace(sc); s != "" {
				cleanScopes = append(cleanScopes, s)
			}
		}
		p.GoogleWorkspace.Scopes = cleanScopes
	}
	p.YouTube = nil
	return v.saveLocked(p, key)
}

// GetGoogleWorkspaceOAuth retrieves saved Gmail/Calendar OAuth settings (falling back to YouTube client ID/secret if set).
func (v *Vault) GetGoogleWorkspaceOAuth() (*GoogleWorkspaceOAuth, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	if p.GoogleWorkspace != nil {
		cp := *p.GoogleWorkspace
		if cp.ClientID == "" && p.YouTube != nil {
			cp.ClientID = p.YouTube.ClientID
			cp.ClientSecret = p.YouTube.ClientSecret
		}
		return &cp, nil
	}
	if p.YouTube != nil && p.YouTube.ClientID != "" {
		return &GoogleWorkspaceOAuth{
			ClientID:     p.YouTube.ClientID,
			ClientSecret: p.YouTube.ClientSecret,
		}, nil
	}
	return nil, ErrVaultNotFound
}

// SetGroqAPIKey stores the encrypted Groq API key used for Whisper STT and optional LLM routing.
func (v *Vault) SetGroqAPIKey(apiKey string) error {
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	p.GroqAPIKey = strings.TrimSpace(apiKey)
	return v.saveLocked(p, key)
}

// GetGroqAPIKey retrieves the encrypted Groq API key.
func (v *Vault) GetGroqAPIKey() (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(p.GroqAPIKey) == "" {
		return "", ErrVaultNotFound
	}
	return p.GroqAPIKey, nil
}

// ExtractAgeSecretKey validates and extracts an AGE-SECRET-KEY-1... line from single-line or age-keygen output.
func ExtractAgeSecretKey(raw string) (string, error) {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "AGE-SECRET-KEY-1") {
			if len(trimmed) < 50 || len(trimmed) > 128 || strings.ContainsAny(trimmed, " \t") {
				return "", errors.New("khóa bí mật Age (AGE-SECRET-KEY-1...) không đúng định dạng")
			}
			return trimmed, nil
		}
	}
	return "", errors.New("không tìm thấy dòng khóa bí mật bắt đầu bằng AGE-SECRET-KEY-1")
}

// SetBackupAgeKey stores the encrypted Age private key inside vault.enc.
func (v *Vault) SetBackupAgeKey(rawKey string) error {
	secretKey, err := ExtractAgeSecretKey(rawKey)
	if err != nil {
		return err
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	p.BackupAgePrivateKey = secretKey
	return v.saveLocked(p, key)
}

// GetBackupAgeKey retrieves the decrypted Age private key from vault.enc.
func (v *Vault) GetBackupAgeKey() (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(p.BackupAgePrivateKey) == "" {
		return "", ErrVaultNotFound
	}
	return p.BackupAgePrivateKey, nil
}

// HasBackupAgeKey reports whether an encrypted Age backup private key is configured in vault.enc.
func (v *Vault) HasBackupAgeKey() (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(p.BackupAgePrivateKey) != "", nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-vault-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
