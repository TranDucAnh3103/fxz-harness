package mcpjarvis

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTMLToMarkdown_StructureAndSanitization(t *testing.T) {
	rawHTML := `
<html>
<head><title>Ignored</title><style>.x{color:red}</style><script>alert(1)</script></head>
<body>
  <nav><a href="/home">Nav</a></nav>
  <h1>API Guide</h1>
  <p>Read <a href="https://example.com/docs">Official Docs</a> and run <code>curl -s</code>.</p>
  <h2>Steps</h2>
  <ul>
    <li>First <b>step</b></li>
    <li>Second step</li>
  </ul>
  <pre><code>line1
line2</code></pre>
</body>
</html>`

	md := htmlToMarkdown(rawHTML)
	if strings.Contains(md, "alert(1)") || strings.Contains(md, "color:red") {
		t.Fatalf("script/style leaked into markdown: %s", md)
	}
	for _, want := range []string{
		"# API Guide",
		"[Official Docs](https://example.com/docs)",
		"`curl -s`",
		"## Steps",
		"- First step",
		"- Second step",
		"```\nline1\nline2\n```",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected markdown to contain %q, got:\n%s", want, md)
		}
	}
}

func TestValidatePublicHTTPURL_SSRFGuards(t *testing.T) {
	blocked := []string{
		"http://127.0.0.1:8080/health",
		"http://localhost:3000/api",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.10/admin",
		"http://10.0.0.5/secret",
		"http://100.123.94.61:17880/",
		"file:///etc/passwd",
		"ftp://example.com/file",
	}
	for _, u := range blocked {
		if err := validatePublicHTTPURL(u); err == nil {
			t.Fatalf("expected SSRF guard to block %q", u)
		}
	}

	if err := validatePublicHTTPURL("https://example.com/docs"); err != nil {
		t.Fatalf("expected public https URL to be allowed, got: %v", err)
	}
}

func TestWebFetchDirectMarkdown(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>Hello</h1><ul><li>Item A</li></ul>"))
	}))
	defer ts.Close()

	res, err := webFetchWithClient(context.Background(), ts.URL, 2000, ts.Client(), false, false)
	if err != nil {
		t.Fatalf("webFetchWithClient failed: %v", err)
	}
	content, _ := res["content"].(string)
	if !strings.Contains(content, "# Hello") || !strings.Contains(content, "- Item A") {
		t.Fatalf("unexpected fetched markdown: %q", content)
	}
}

func TestWebFetchBlocksLoopbackRedirect(t *testing.T) {
	privateTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("internal secret"))
	}))
	defer privateTarget.Close()

	hc := newPublicSafeHTTPClient(5e9)
	req, err := http.NewRequest(http.MethodGet, privateTarget.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := hc.CheckRedirect(req, []*http.Request{req}); err == nil {
		t.Fatalf("expected CheckRedirect to block loopback redirect target %s", privateTarget.URL)
	}
}
