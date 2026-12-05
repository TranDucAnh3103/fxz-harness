package store

import (
	"context"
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
