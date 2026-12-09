package mcpeco

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactQuotaSummaryGroupsSharedPoolsAndByAccount(t *testing.T) {
	items := []QuotaStatusItem{
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini-4-carbon-high", RemainingPct: 13, ResetAt: "2026-12-13T04:07:17Z", StatusTier: "red"},
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini-4-carbon-low", RemainingPct: 13, ResetAt: "2026-12-13T04:07:17Z", StatusTier: "red"},
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini-4-hydrogen-high", RemainingPct: 13, ResetAt: "2026-12-13T04:07:17Z", StatusTier: "red"},
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini-4-hydrogen-low", RemainingPct: 13, ResetAt: "2026-12-13T04:07:17Z", StatusTier: "red"},
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini-3.1-flash-image", RemainingPct: 13, ResetAt: "2026-12-13T04:07:17Z", StatusTier: "red"},
		{Provider: "antigravity", Account: "stevejohn0174@gmail.com", ModelID: "gemini_session", RemainingPct: 98, ResetAt: "2026-12-09T19:37:41Z", StatusTier: "ok"},
		{Provider: "openai", Account: "plus@example.com", ModelID: "gpt-5", RemainingPct: 100, Unlimited: true, StatusTier: "ok"},
	}
	res := CompactQuotaSummary(items, "https://9router.stephen.id.vn")
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal compact summary: %v", err)
	}
	s := string(raw)
	for _, want := range []string{
		`"by_account":[`,
		`"handle":"stevejohn0174"`,
		`"status":"red"`,
		`"reset_ict":"11:07 13/12"`,
		`Session 98%`,
		`"pools":[`,
		`"provider":"Antigravity"`,
		`Gemini 4 Carbon (2)`,
		`Gemini 4 Hydrogen (2)`,
		`Gemini 3.1 Flash Image`,
		`"low_accounts":1`,
		`"ok_accounts":1`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected %q in compact summary JSON:\n%s", want, s)
		}
	}
}
