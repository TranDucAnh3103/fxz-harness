package textutil

import "testing"

func TestLimitDiscordLinkEmbeds(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		maxEmbeds int
		want      string
	}{
		{
			name:      "single bare URL unchanged",
			input:     "Check https://wavelink-audio-app.zhost.education/player/1 now",
			maxEmbeds: 1,
			want:      "Check https://wavelink-audio-app.zhost.education/player/1 now",
		},
		{
			name:      "multiple bare URLs keep only first unwrapped",
			input:     "1: https://wl.example/1\n2: https://wl.example/2\n3: https://wl.example/3\nFooter: https://wl.example",
			maxEmbeds: 1,
			want:      "1: https://wl.example/1\n2: <https://wl.example/2>\n3: <https://wl.example/3>\nFooter: <https://wl.example>",
		},
		{
			name:      "markdown links wrap URL inside parens",
			input:     "[First](https://a.example) and [Second](https://b.example/path).",
			maxEmbeds: 1,
			want:      "[First](https://a.example) and [Second](<https://b.example/path>).",
		},
		{
			name:      "already suppressed link stays untouched and does not consume embed budget",
			input:     "Skip <https://a.example>, embed https://b.example, wrap https://c.example.",
			maxEmbeds: 1,
			want:      "Skip <https://a.example>, embed https://b.example, wrap <https://c.example>.",
		},
		{
			name:      "fenced code blocks and inline code ignored",
			input:     "Inline `https://code.example` and:\n```text\nhttps://fenced.example\n```\nReal 1: https://one.example\nReal 2: https://two.example",
			maxEmbeds: 1,
			want:      "Inline `https://code.example` and:\n```text\nhttps://fenced.example\n```\nReal 1: https://one.example\nReal 2: <https://two.example>",
		},
		{
			name:      "parenthesized URLs and balanced parens",
			input:     "First (https://en.wikipedia.org/wiki/Go_(programming_language)), second (https://example.org/foo_(bar)).",
			maxEmbeds: 1,
			want:      "First (https://en.wikipedia.org/wiki/Go_(programming_language)), second (<https://example.org/foo_(bar)>).",
		},
		{
			name:      "zero embeds wraps all bare URLs",
			input:     "See https://a.example and https://b.example!",
			maxEmbeds: 0,
			want:      "See <https://a.example> and <https://b.example>!",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := LimitDiscordLinkEmbeds(tc.input, tc.maxEmbeds)
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			// Idempotency check
			got2 := LimitDiscordLinkEmbeds(got, tc.maxEmbeds)
			if got2 != got {
				t.Fatalf("not idempotent:\nfirst:\n%s\nsecond:\n%s", got, got2)
			}
		})
	}
}
