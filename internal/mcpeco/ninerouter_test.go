package mcpeco

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactQuotaSummaryGroupsSharedPools(t *testing.T) {
	items := []QuotaStatusItem{
		{Provider: "antigravity", Account: "main@example.com", ModelID: "gemini-4-carbon-high", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "main@example.com", ModelID: "gemini-4-carbon-low", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "main@example.com", ModelID: "gemini-4-hydrogen-high", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "main@example.com", ModelID: "gemini-4-hydrogen-low", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "main@example.com", ModelID: "gemini-3.1-flash-image", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "openai", Account: "plus@example.com", ModelID: "gpt-5", RemainingPct: 100, Unlimited: true, StatusTier: "ok"},
	}
	res := CompactQuotaSummary(items, "https://9router.stephen.id.vn")
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal compact summary: %v", err)
	}
	s := string(raw)
	for _, want := range []string{
		`"pools":[`,
		`"provider":"Antigravity"`,
		`"model_count":5`,
		`Gemini 4 Carbon (2)`,
		`Gemini 4 Hydrogen (2)`,
		`Gemini 3.1 Flash Image`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected %q in compact summary JSON:\n%s", want, s)
		}
	}
}
