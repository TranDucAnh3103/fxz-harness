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

func TestCompactWaveLinkAudioListJSON_CamelCaseRealSchema(t *testing.T) {
	raw := json.RawMessage(`{
		"success": true,
		"data": [
			{
				"id": 99,
				"title": "Truyen Tien Hiep",
				"youtubeVideoId": "dQw4w9WgXcQ",
				"youtubeUrl": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
				"author": "Tac Gia A",
				"categoryName": "Tien Hiep",
				"category": {"id": 3, "name": "Tien Hiep", "description": "Very long description", "createdAt": "2026-01-01"},
				"tags": [{"id": 1, "name": "tu-tien", "slug": "tu-tien"}],
				"formattedDuration": "01:23:45",
				"totalEpisodes": 5,
				"status": "ACTIVE",
				"streamStatus": "OK",
				"isVipOnly": false,
				"viewCount": 1200,
				"createdAt": "2026-12-01T00:00:00Z",
				"description": "Huge unused description"
			}
		]
	}`)

	out := CompactWaveLinkAudioListJSON(raw)
	for _, want := range []string{`"youtubeVideoId":"dQw4w9WgXcQ"`, `"categoryName":"Tien Hiep"`, `"formattedDuration":"01:23:45"`, `"author":"Tac Gia A"`, `"status":"ACTIVE"`, `"streamStatus":"OK"`, `"viewCount":1200`, `"tu-tien"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %s in compacted output, got %s", want, out)
		}
	}
	for _, unwanted := range []string{"Huge unused description", "Very long description", `"slug"`} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("expected %s stripped from compacted output, got %s", unwanted, out)
		}
	}
}
