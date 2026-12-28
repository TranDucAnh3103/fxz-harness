package mcpeco

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

const ytLastSyncKVKey = "yt_last_sync_report_v1"

// LastSyncItem is a compact item stored for instant follow-up questions ("3 cái nào trùng ?").
type LastSyncItem struct {
	PlaylistTitle   string `json:"playlist_title,omitempty"`
	VideoID         string `json:"video_id"`
	Title           string `json:"title"`
	WaveLinkAudioID int64  `json:"wavelink_audio_id,omitempty"`
	Error           string `json:"error,omitempty"`
}

// LastSyncSummary holds the persisted compact report of the latest WaveLink sync run.
type LastSyncSummary struct {
	Timestamp        string         `json:"timestamp"`
	Status           string         `json:"status"`
	PlaylistsScanned int            `json:"playlists_scanned"`
	ImportedCount    int            `json:"imported_count"`
	DuplicateCount   int            `json:"duplicate_count"`
	FailedCount      int            `json:"failed_count"`
	PendingRemaining int            `json:"pending_remaining"`
	Imported         []LastSyncItem `json:"imported,omitempty"`
	Duplicates       []LastSyncItem `json:"duplicates,omitempty"`
	Failed           []LastSyncItem `json:"failed,omitempty"`
	CoverageWarnings []string       `json:"coverage_warnings,omitempty"`
	PlaylistErrors   []string       `json:"playlist_errors,omitempty"`
}

func buildLastSyncSummary(report SyncReport, err error) LastSyncSummary {
	sum := LastSyncSummary{
		Timestamp:        time.Now().In(time.FixedZone("ICT", 7*3600)).Format("2006-01-02 15:04:05 ICT"),
		Status:           report.Status(err),
		PlaylistsScanned: report.PlaylistsScanned,
		ImportedCount:    report.ImportedCount,
		DuplicateCount:   report.DuplicateCount,
		FailedCount:      report.FailedCount,
		PendingRemaining: report.PendingRemaining,
		CoverageWarnings: report.CoverageWarnings,
		PlaylistErrors:   report.PlaylistErrors,
	}
	const capItems = 25
	for _, r := range report.Results {
		it := LastSyncItem{
			PlaylistTitle:   r.PlaylistTitle,
			VideoID:         r.VideoID,
			Title:           r.Title,
			WaveLinkAudioID: r.WaveLinkAudioID,
			Error:           r.Error,
		}
		switch r.Status {
		case "imported":
			if len(sum.Imported) < capItems {
				sum.Imported = append(sum.Imported, it)
			}
		case "duplicate":
			if len(sum.Duplicates) < capItems {
				sum.Duplicates = append(sum.Duplicates, it)
			}
		case "failed":
			if len(sum.Failed) < capItems {
				sum.Failed = append(sum.Failed, it)
			}
		}
	}
	return sum
}

func saveLastSyncSummary(ctx context.Context, st *store.Store, report SyncReport, runErr error) {
	if st == nil {
		return
	}
	sum := buildLastSyncSummary(report, runErr)
	b, err := json.Marshal(sum)
	if err != nil {
		return
	}
	_ = st.SetKV(ctx, ytLastSyncKVKey, string(b))
}

func registerYouTubeLastSyncTool(srv *mcpproto.Server, st *store.Store) {
	srv.Register(mcpproto.Tool{
		Name:        "yt_last_sync",
		Description: "Instant SQLite lookup (<10ms) of the latest WaveLink sync run: exact titles and IDs of imported, duplicate, and failed videos. Always call this FIRST for follow-up questions like 'which 3 were duplicates?' instead of re-running sync, reading logs, or running shell/SQL commands.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			if st == nil {
				return `{"status":"unavailable","message":"store not initialized"}`, nil
			}
			raw, err := st.GetKV(ctx, ytLastSyncKVKey)
			if err != nil {
				return "", err
			}
			if raw == "" {
				return `{"status":"empty","message":"Chưa có lượt đồng bộ WaveLink nào được lưu."}`, nil
			}
			return raw, nil
		},
	})
}
