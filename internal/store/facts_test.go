package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticFactsLifecycleAndSecretRejection(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "facts.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	f1, err := st.UpsertStaticFact(ctx, "ports", "9router-port", "20128", "9Router AI Gateway")
	if err != nil {
		t.Fatalf("UpsertStaticFact ports: %v", err)
	}
	if f1.Key != "9router_port" || f1.Category != "ports" {
		t.Fatalf("unexpected fact normalization: %+v", f1)
	}

	if _, err := st.UpsertStaticFact(ctx, "urls", "wavelink_web", "https://wavelink-audio-app.zhost.education/home", "WaveLink Web"); err != nil {
		t.Fatalf("UpsertStaticFact urls: %v", err)
	}

	// Update existing fact
	f1Updated, err := st.UpsertStaticFact(ctx, "ports", "9router_port", "20128", "Updated note")
	if err != nil {
		t.Fatalf("update fact: %v", err)
	}
	if f1Updated.Note != "Updated note" {
		t.Fatalf("expected updated note, got %q", f1Updated.Note)
	}

	// Filter by category and query
	ports, err := st.ListStaticFacts(ctx, "ports", "")
	if err != nil || len(ports) != 1 {
		t.Fatalf("ListStaticFacts(ports) = %v, %d", err, len(ports))
	}
	searched, err := st.ListStaticFacts(ctx, "", "zhost")
	if err != nil || len(searched) != 1 || searched[0].Key != "wavelink_web" {
		t.Fatalf("ListStaticFacts(query=zhost) = %v, %+v", err, searched)
	}

	// Reject secret-like values
	for _, secretVal := range []string{
		"gsk_fake_dummy_token_value",
		"AQ.Ab8FAKE_TOKEN_TEST",
		"gho_1234567890",
		"Bearer abcdef",
		"-----BEGIN RSA PRIVATE KEY-----",
	} {
		if _, err := st.UpsertStaticFact(ctx, "infra", "bad_key", secretVal, ""); err == nil || !strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected secret rejection for %q, got err=%v", secretVal, err)
		}
	}

	// Delete
	deleted, err := st.DeleteStaticFact(ctx, "9router_port")
	if err != nil || !deleted {
		t.Fatalf("DeleteStaticFact = %v, %v", deleted, err)
	}
	after, err := st.ListStaticFacts(ctx, "ports", "")
	if err != nil || len(after) != 0 {
		t.Fatalf("expected 0 ports after delete, got %d (%v)", len(after), err)
	}
}
