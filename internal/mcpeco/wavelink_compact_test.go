package mcpeco

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactWaveLinkAudioListJSON(t *testing.T) {
	longDesc := strings.Repeat("x", 400)
	raw := json.RawMessage(`{
		"data": [
			{
				"id": 42,
				"title": "Go Concurrency",
				"youtube_id": "abc123",
				"web_url": "https://wavelink-audio-app.zhost.education/player/42",
				"stream_url": "https://cdn.example/very-long-stream-url",
				"thumbnail_url": "https://i.ytimg.com/vi/abc123/hqdefault.jpg",
				"description": "` + longDesc + `",
				"transcript": "` + longDesc + `",
				"lyrics": "",
				"tags": [],
				"extra_null": null
			}
		],
		"total": 1
	}`)

	out := CompactWaveLinkAudioListJSON(raw)
	if len(out) >= len(raw) {
		t.Fatalf("expected compacted JSON smaller than input (%d vs %d)", len(out), len(raw))
	}
	if !strings.Contains(out, `"Go Concurrency"`) || !strings.Contains(out, `"abc123"`) || !strings.Contains(out, `"total":1`) {
		t.Fatalf("essential fields lost: %s", out)
	}
	if strings.Contains(out, "extra_null") || strings.Contains(out, `"lyrics"`) || strings.Contains(out, `"tags"`) ||
		strings.Contains(out, "thumbnail_url") || strings.Contains(out, "stream_url") || strings.Contains(out, `"description"`) {
		t.Fatalf("expected non-essential/empty fields stripped: %s", out)
	}
	if strings.Contains(out, longDesc) {
		t.Fatalf("expected description/transcript removed: %s", out)
	}
}
