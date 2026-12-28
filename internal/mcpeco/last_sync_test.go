package mcpeco

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestSaveAndReadLastSyncSummary(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	report := SyncReport{
		PlaylistsScanned: 1,
		ImportedCount:    1,
		DuplicateCount:   2,
		Results: []SyncResult{
			{VideoID: "v1", Title: "New Audio", Status: "imported", WaveLinkAudioID: 101},
			{VideoID: "v2", Title: "Dup Audio 1", Status: "duplicate", WaveLinkAudioID: 5},
			{VideoID: "v3", Title: "Dup Audio 2", Status: "duplicate", WaveLinkAudioID: 9},
		},
	}
	saveLastSyncSummary(ctx, st, report, nil)

	raw, err := st.GetKV(ctx, ytLastSyncKVKey)
	if err != nil || raw == "" {
		t.Fatalf("expected persisted summary, got err=%v raw=%q", err, raw)
	}
	var got LastSyncSummary
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.DuplicateCount != 2 || len(got.Duplicates) != 2 || got.Duplicates[0].Title != "Dup Audio 1" {
		t.Fatalf("unexpected duplicate list: %+v", got.Duplicates)
	}
	if got.ImportedCount != 1 || len(got.Imported) != 1 || got.Imported[0].Title != "New Audio" {
		t.Fatalf("unexpected imported list: %+v", got.Imported)
	}
}
