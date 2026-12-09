package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestEcosystemStorePlaylistsBootsQuotaAndReleases(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "eco.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Normalize URL -> playlist_id
	pid, err := st.WatchPlaylist(ctx, "https://www.youtube.com/playlist?list=PL1234567890_ab", "Podcast Go", "1578771670473248889")
	if err != nil || pid != "PL1234567890_ab" {
		t.Fatalf("unexpected WatchPlaylist result pid=%q err=%v", pid, err)
	}

	pls, err := st.ListWatchedPlaylists(ctx)
	if err != nil || len(pls) != 1 || !pls[0].Enabled {
		t.Fatalf("unexpected playlists: %+v err=%v", pls, err)
	}

	imported, err := st.IsVideoImported(ctx, "vid1")
	if err != nil || imported {
		t.Fatalf("expected vid1 not imported yet")
	}
	if err := st.RecordImportedVideo(ctx, ImportedVideo{
		VideoID:         "vid1",
		PlaylistID:      pid,
		Title:           "Go Concurrency",
		ChannelTitle:    "Stephen",
		WaveLinkAudioID: 42,
		Status:          "imported",
	}); err != nil {
		t.Fatalf("RecordImportedVideo: %v", err)
	}
	imported, err = st.IsVideoImported(ctx, "vid1")
	if err != nil || !imported {
		t.Fatalf("expected vid1 imported=true")
	}
	recentVids, err := st.ListRecentImportedVideos(ctx, 10)
	if err != nil || len(recentVids) != 1 || recentVids[0].WaveLinkAudioID != 42 {
		t.Fatalf("unexpected recent videos: %+v err=%v", recentVids, err)
	}

	// Boot event dedup
	inserted, bootRowID, err := st.TryRecordBootEvent(ctx, BootEvent{
		BootID:          "boot-uuid-1",
		BootedAt:        "2026-12-05T20:00:00+07:00",
		UptimeSec:       25,
		ServicesSummary: "9router=active,picoclaw=active",
		TunnelsJSON:     `{"wavelink":"https://a.trycloudflare.com"}`,
	})
	if err != nil || !inserted || bootRowID == 0 {
		t.Fatalf("expected first boot inserted=true, got inserted=%v err=%v", inserted, err)
	}
	inserted2, _, err := st.TryRecordBootEvent(ctx, BootEvent{BootID: "boot-uuid-1", BootedAt: "x", ServicesSummary: "y", TunnelsJSON: "{}"})
	if err != nil || inserted2 {
		t.Fatalf("expected duplicate boot ignored")
	}
	if err := st.MarkBootEventNotified(ctx, bootRowID); err != nil {
		t.Fatalf("MarkBootEventNotified: %v", err)
	}
	boots, err := st.ListBootEvents(ctx, 5)
	if err != nil || len(boots) != 1 || !boots[0].Notified {
		t.Fatalf("unexpected boots: %+v err=%v", boots, err)
	}

	// Quota dedup across yellow -> same yellow -> escalated red -> recovered
	send1, err := st.ShouldSendQuotaAlert(ctx, "ag-1:gemini-4-hydrogen-high", "yellow", "2026-12-05T15:00:00Z", 40)
	if err != nil || !send1 {
		t.Fatalf("expected first yellow alert true")
	}
	send2, err := st.ShouldSendQuotaAlert(ctx, "ag-1:gemini-4-hydrogen-high", "yellow", "2026-12-05T15:00:00Z", 35)
	if err != nil || send2 {
		t.Fatalf("expected duplicate yellow alert suppressed")
	}
	send3, err := st.ShouldSendQuotaAlert(ctx, "ag-1:gemini-4-hydrogen-high", "red", "2026-12-05T15:00:00Z", 15)
	if err != nil || !send3 {
		t.Fatalf("expected escalated red alert true")
	}
	if err := st.ClearQuotaAlert(ctx, "ag-1:gemini-4-hydrogen-high"); err != nil {
		t.Fatalf("ClearQuotaAlert: %v", err)
	}

	// Release claim
	rel1, err := st.TryClaimReleaseAnnouncement(ctx, "v0.4.0")
	if err != nil || !rel1 {
		t.Fatalf("expected first release claim true")
	}
	rel2, err := st.TryClaimReleaseAnnouncement(ctx, "v0.4.0")
	if err != nil || rel2 {
		t.Fatalf("expected duplicate release claim false")
	}
}

func TestPlaylistChunking10VideosRule(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "chunks.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	pid, err := st.WatchPlaylist(ctx, "PLchunkTest01", "Chunk Test", "chan-1")
	if err != nil {
		t.Fatalf("WatchPlaylist: %v", err)
	}

	makeItems := func(start, end int) []PlaylistChunkItem {
		var list []PlaylistChunkItem
		for i := start; i <= end; i++ {
			list = append(list, PlaylistChunkItem{
				VideoID: fmt.Sprintf("v-%02d", i),
				Title:   fmt.Sprintf("Track %02d", i),
			})
		}
		return list
	}

	// 1. Assign 8 videos -> Chunk 1 has 8 items, even if all 8 synced, skip MUST remain false.
	assigned, err := st.AssignVideosToPlaylistChunks(ctx, pid, makeItems(1, 8), DefaultYTChunkCapacity)
	if err != nil || assigned != 8 {
		t.Fatalf("AssignVideos(1..8) got %d err=%v", assigned, err)
	}
	for i := 1; i <= 8; i++ {
		if err := st.UpdatePlaylistChunkItemStatus(ctx, pid, fmt.Sprintf("v-%02d", i), "imported", int64(100+i)); err != nil {
			t.Fatalf("UpdatePlaylistChunkItemStatus: %v", err)
		}
	}
	ch1, err := st.RecomputePlaylistChunkState(ctx, pid, 1)
	if err != nil {
		t.Fatalf("RecomputePlaylistChunkState: %v", err)
	}
	if ch1.VideoCount != 8 || ch1.SyncedCount != 8 || ch1.Skip {
		t.Fatalf("8/8 chunk must NOT be skipped yet: %+v", ch1)
	}

	// 2. Add 3 more videos (9, 10, 11): 9 and 10 fill Chunk 1; 11 creates Chunk 2!
	assigned, err = st.AssignVideosToPlaylistChunks(ctx, pid, makeItems(1, 11), DefaultYTChunkCapacity)
	if err != nil || assigned != 3 {
		t.Fatalf("AssignVideos(1..11) got %d want 3 err=%v", assigned, err)
	}
	chunks, err := st.ListPlaylistChunks(ctx, pid, false)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %+v err=%v", chunks, err)
	}
	if chunks[0].ChunkIndex != 1 || chunks[0].VideoCount != 10 || chunks[0].Skip {
		t.Fatalf("chunk 1 before 9,10 sync unexpected: %+v", chunks[0])
	}
	if chunks[1].ChunkIndex != 2 || chunks[1].VideoCount != 1 || chunks[1].Skip {
		t.Fatalf("chunk 2 unexpected: %+v", chunks[1])
	}

	// 3. Sync v-09 as imported, v-10 as failed -> Chunk 1 still skip=false (9/10).
	_ = st.UpdatePlaylistChunkItemStatus(ctx, pid, "v-09", "imported", 109)
	_ = st.UpdatePlaylistChunkItemStatus(ctx, pid, "v-10", "failed", 0)
	ch1, err = st.RecomputePlaylistChunkState(ctx, pid, 1)
	if err != nil || ch1.SyncedCount != 9 || ch1.Skip {
		t.Fatalf("chunk 1 with 1 failed must NOT skip: %+v err=%v", ch1, err)
	}

	// 4. Retry v-10 as duplicate (already in WaveLink) -> 10/10 synced -> Chunk 1 sealed (skip=true)!
	_ = st.UpdatePlaylistChunkItemStatus(ctx, pid, "v-10", "duplicate", 110)
	ch1, err = st.RecomputePlaylistChunkState(ctx, pid, 1)
	if err != nil || ch1.SyncedCount != 10 || !ch1.Skip {
		t.Fatalf("chunk 1 10/10 must be sealed (skip=true): %+v err=%v", ch1, err)
	}

	// 5. ListPlaylistChunks(onlyActive=true) returns only Chunk 2.
	active, err := st.ListPlaylistChunks(ctx, pid, true)
	if err != nil || len(active) != 1 || active[0].ChunkIndex != 2 {
		t.Fatalf("expected only chunk 2 active, got %+v err=%v", active, err)
	}
}
