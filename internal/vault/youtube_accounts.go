package vault

import (
	"fmt"
	"sort"
)

type YouTubeAccountSummary struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (v *Vault) ListYouTubeAccounts() ([]YouTubeAccountSummary, error) {
	unlock, err := v.lockWithFile()
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]YouTubeAccountSummary, 0, len(p.YouTubeAccounts))
	for id, auth := range p.YouTubeAccounts {
		out = append(out, YouTubeAccountSummary{ID: id, Label: auth.AccountLabel})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label == out[j].Label {
			return out[i].ID < out[j].ID
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}

func (v *Vault) GetYouTubeAccount(id string) (*YouTubeOAuth, error) {
	unlock, err := v.lockWithFile()
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	auth, ok := p.YouTubeAccounts[id]
	if !ok {
		return nil, fmt.Errorf("tài khoản YouTube %q chưa được kết nối", id)
	}
	return &auth, nil
}

func (v *Vault) SaveYouTubeAccount(id string, auth YouTubeOAuth) error {
	if id == "" || auth.RefreshToken == "" || auth.ClientID == "" || auth.ClientSecret == "" {
		return fmt.Errorf("thiếu thông tin OAuth của tài khoản YouTube")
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
	if p.YouTubeAccounts == nil {
		p.YouTubeAccounts = make(map[string]YouTubeOAuth)
	}
	p.YouTubeAccounts[id] = auth
	return v.saveLocked(p, key)
}
