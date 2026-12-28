package webhook

import (
	"strings"
	"testing"
)

func TestEvaluateCloudreveDiskIssue(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)
	if msg := evaluateCloudreveDiskIssue(50, 15*gib, 30*gib); msg != "" {
		t.Fatalf("expected no issue at 50%%, got %q", msg)
	}
	if msg := evaluateCloudreveDiskIssue(82, 24*gib, 30*gib); !strings.Contains(msg, "dùng cao") {
		t.Fatalf("expected warn at 82%%, got %q", msg)
	}
	if msg := evaluateCloudreveDiskIssue(92, 27*gib, 30*gib); !strings.Contains(msg, "nghiêm trọng") {
		t.Fatalf("expected critical at 92%%, got %q", msg)
	}
}
