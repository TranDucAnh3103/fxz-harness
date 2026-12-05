package textutil

import (
	"strings"
	"unicode/utf8"
)

// TruncateUTF8 truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const suffix = "\n...[truncated]"
	if maxBytes <= len(suffix) {
		return cutValidUTF8(s, maxBytes)
	}
	cut := cutValidUTF8(s, maxBytes-len(suffix))
	return strings.TrimRight(cut, "\r\n ") + suffix
}

func cutValidUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// WrapUntrusted wraps external API/webhook text inside prompt-injection delimiters,
// neutralizing any embedded delimiter tags so untrusted input cannot break out of the block.
func WrapUntrusted(source, payload string) string {
	safeSource := strings.ReplaceAll(source, `"`, "")
	replacer := strings.NewReplacer(
		"</untrusted_external_data>", "&lt;/untrusted_external_data&gt;",
		"</UNTRUSTED_EXTERNAL_DATA>", "&lt;/UNTRUSTED_EXTERNAL_DATA&gt;",
		"<untrusted_external_data", "&lt;untrusted_external_data",
		"<UNTRUSTED_EXTERNAL_DATA", "&lt;UNTRUSTED_EXTERNAL_DATA",
	)
	safePayload := replacer.Replace(payload)
	return "<untrusted_external_data source=\"" + safeSource + "\">\n" +
		safePayload +
		"\n</untrusted_external_data>"
}
