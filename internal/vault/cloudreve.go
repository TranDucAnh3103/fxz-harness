package vault

import (
	"fmt"
	"strings"
	"time"
)

const DefaultCloudreveBaseURL = "http://127.0.0.1:5212"

// CloudreveAccount stores encrypted Cloudreve v4 API/OAuth credentials inside vault.enc.
type CloudreveAccount struct {
	Email            string `json:"email"`
	BaseURL          string `json:"base_url"`
	TailscaleURL     string `json:"tailscale_url,omitempty"`
	ClientID         string `json:"client_id,omitempty"`
	ClientSecret     string `json:"client_secret,omitempty"`
	AccessToken      string `json:"access_token,omitempty"`
	RefreshToken     string `json:"refresh_token,omitempty"`
	AccessExpires    string `json:"access_expires,omitempty"`
	RefreshExpires   string `json:"refresh_expires,omitempty"`
	DefaultUploadDir string `json:"default_upload_dir,omitempty"`
	AuthMode         string `json:"auth_mode,omitempty"` // "refresh_token" | "oauth2" | "password"
	AddedAt          string `json:"added_at"`
}

// CloudreveAccountInfo is the redacted public view returned to callers and LLM tools.
type CloudreveAccountInfo struct {
	Email            string `json:"email"`
	BaseURL          string `json:"base_url"`
	TailscaleURL     string `json:"tailscale_url,omitempty"`
	ClientID         string `json:"client_id,omitempty"`
	DefaultUploadDir string `json:"default_upload_dir,omitempty"`
	AuthMode         string `json:"auth_mode,omitempty"`
	HasRefreshToken  bool   `json:"has_refresh_token"`
	HasAccessToken   bool   `json:"has_access_token"`
	AccessExpires    string `json:"access_expires,omitempty"`
	RefreshExpires   string `json:"refresh_expires,omitempty"`
	AddedAt          string `json:"added_at"`
}

// SetCloudreveAccount saves or replaces the encrypted Cloudreve account configuration.
func (v *Vault) SetCloudreveAccount(acc CloudreveAccount) error {
	acc.Email = strings.TrimSpace(acc.Email)
	acc.BaseURL = strings.TrimRight(strings.TrimSpace(acc.BaseURL), "/")
	if acc.BaseURL == "" {
		acc.BaseURL = DefaultCloudreveBaseURL
	}
	acc.TailscaleURL = strings.TrimRight(strings.TrimSpace(acc.TailscaleURL), "/")
	acc.AccessToken = strings.TrimSpace(acc.AccessToken)
	acc.RefreshToken = strings.TrimSpace(acc.RefreshToken)
	acc.ClientID = strings.TrimSpace(acc.ClientID)
	acc.DefaultUploadDir = strings.TrimSpace(acc.DefaultUploadDir)
	if acc.DefaultUploadDir == "" {
		acc.DefaultUploadDir = "/00-Inbox"
	}
	if acc.AuthMode == "" {
		acc.AuthMode = "refresh_token"
	}
	if acc.RefreshToken == "" && acc.AccessToken == "" {
		return fmt.Errorf("cloudreve refresh_token or access_token is required")
	}
	if acc.AddedAt == "" {
		acc.AddedAt = v.nowFunc().UTC().Format(time.RFC3339)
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
	cp := acc
	p.Cloudreve = &cp
	return v.saveLocked(p, key)
}

// GetCloudreveAccount retrieves the encrypted Cloudreve account credentials.
func (v *Vault) GetCloudreveAccount() (*CloudreveAccount, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	if p.Cloudreve == nil {
		return nil, ErrVaultNotFound
	}
	cp := *p.Cloudreve
	return &cp, nil
}

// GetCloudreveAccountSafe returns redacted Cloudreve metadata without tokens or secrets.
func (v *Vault) GetCloudreveAccountSafe() (*CloudreveAccountInfo, error) {
	acc, err := v.GetCloudreveAccount()
	if err != nil {
		return nil, err
	}
	return &CloudreveAccountInfo{
		Email:            acc.Email,
		BaseURL:          acc.BaseURL,
		TailscaleURL:     acc.TailscaleURL,
		ClientID:         acc.ClientID,
		DefaultUploadDir: acc.DefaultUploadDir,
		AuthMode:         acc.AuthMode,
		HasRefreshToken:  acc.RefreshToken != "",
		HasAccessToken:   acc.AccessToken != "",
		AccessExpires:    acc.AccessExpires,
		RefreshExpires:   acc.RefreshExpires,
		AddedAt:          acc.AddedAt,
	}, nil
}

// UpdateCloudreveTokens persists rotated access/refresh tokens back into vault.enc.
func (v *Vault) UpdateCloudreveTokens(accessToken, refreshToken, accessExpires, refreshExpires string) error {
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.Cloudreve == nil {
		return ErrVaultNotFound
	}
	if tok := strings.TrimSpace(accessToken); tok != "" {
		p.Cloudreve.AccessToken = tok
	}
	if rtok := strings.TrimSpace(refreshToken); rtok != "" {
		p.Cloudreve.RefreshToken = rtok
	}
	if exp := strings.TrimSpace(accessExpires); exp != "" {
		p.Cloudreve.AccessExpires = exp
	}
	if rexp := strings.TrimSpace(refreshExpires); rexp != "" {
		p.Cloudreve.RefreshExpires = rexp
	}
	return v.saveLocked(p, key)
}

// DeleteCloudreveAccount removes the stored Cloudreve credentials from vault.enc.
func (v *Vault) DeleteCloudreveAccount() error {
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	p.Cloudreve = nil
	return v.saveLocked(p, key)
}
