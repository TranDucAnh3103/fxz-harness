package mcpsec

import (
	"strings"
	"testing"
)

func TestRenderOTPEmailHTMLMonochromeAndQuickCopy(t *testing.T) {
	htmlOut := renderOTPEmailHTML(
		"Chronos Harness",
		"Khôi phục mã PIN Root 6 số",
		"<script>alert(1)</script>",
		"482910",
		"19:45:00 · 08/12/2026 ICT",
	)

	checks := []string{
		"CHRONOS HARNESS",
		"482910",
		"user-select: all",
		"@keyframes otpCardIn",
		"@keyframes otpCodeReveal",
		"background-color:#000000",
		"15 phút",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	}
	for _, want := range checks {
		if !strings.Contains(htmlOut, want) {
			t.Fatalf("expected HTML OTP email to contain %q", want)
		}
	}
	if strings.Contains(htmlOut, "<script>alert(1)</script>") {
		t.Fatalf("expected detail to be HTML-escaped")
	}
}

func TestBuildMultipartMIMEMessage(t *testing.T) {
	raw := string(buildMultipartMIMEMessage(
		"Chronos Harness",
		"develop@stephen.id.vn",
		"tranducanh31032006@gmail.com",
		"[Chronos Harness · Bảo mật] Mã OTP",
		"Ma OTP: 482910",
		"<html><body>482910</body></html>",
	))

	for _, want := range []string{
		"From: ",
		"<develop@stephen.id.vn>",
		"To: <tranducanh31032006@gmail.com>",
		"multipart/alternative",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Type: text/html; charset=UTF-8",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("expected MIME message to contain %q", want)
		}
	}
}
