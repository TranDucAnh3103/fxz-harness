package textutil

import "strings"

// LimitDiscordLinkEmbeds ensures at most maxEmbeds HTTP/HTTPS URLs in a Discord
// message remain unwrapped (generating preview cards). Any additional URLs are
// wrapped in <...> so Discord keeps them clickable without spawning extra cards.
// URLs inside code fences, inline code spans, or already wrapped in <...> are
// left untouched.
func LimitDiscordLinkEmbeds(content string, maxEmbeds int) string {
	if maxEmbeds < 0 {
		maxEmbeds = 0
	}
	if content == "" || (!strings.Contains(content, "http://") && !strings.Contains(content, "https://")) {
		return content
	}

	var sb strings.Builder
	sb.Grow(len(content) + 16)

	embedCount := 0
	n := len(content)
	for i := 0; i < n; {
		// 1. Preserve fenced code blocks (```...```) verbatim.
		if strings.HasPrefix(content[i:], "```") {
			endRel := strings.Index(content[i+3:], "```")
			if endRel == -1 {
				sb.WriteString(content[i:])
				break
			}
			end := i + 3 + endRel + 3
			sb.WriteString(content[i:end])
			i = end
			continue
		}

		// 2. Preserve inline code spans (`...`) verbatim.
		if content[i] == '`' {
			tickLen := 1
			for i+tickLen < n && content[i+tickLen] == '`' {
				tickLen++
			}
			delim := content[i : i+tickLen]
			endRel := strings.Index(content[i+tickLen:], delim)
			if endRel == -1 {
				sb.WriteString(delim)
				i += tickLen
				continue
			}
			end := i + tickLen + endRel + tickLen
			sb.WriteString(content[i:end])
			i = end
			continue
		}

		// 3. Preserve already-suppressed <http://...> / <https://...> links verbatim
		// without counting them against maxEmbeds (idempotent).
		if strings.HasPrefix(content[i:], "<http://") || strings.HasPrefix(content[i:], "<https://") {
			closeRel := -1
			for j := i + 1; j < n; j++ {
				ch := content[j]
				if ch == '>' {
					closeRel = j - i
					break
				}
				if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
					break
				}
			}
			if closeRel > 0 {
				sb.WriteString(content[i : i+closeRel+1])
				i += closeRel + 1
				continue
			}
		}

		// 4. Match http:// or https:// URLs.
		if strings.HasPrefix(content[i:], "http://") || strings.HasPrefix(content[i:], "https://") {
			end := scanURLTokenEnd(content, i)
			if end > i {
				rawURL := content[i:end]
				if embedCount < maxEmbeds {
					sb.WriteString(rawURL)
					embedCount++
				} else {
					sb.WriteByte('<')
					sb.WriteString(rawURL)
					sb.WriteByte('>')
				}
				i = end
				continue
			}
		}

		sb.WriteByte(content[i])
		i++
	}

	return sb.String()
}

func scanURLTokenEnd(s string, start int) int {
	n := len(s)
	openParens := 0
	end := start
	for end < n {
		ch := s[end]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' ||
			ch == '<' || ch == '>' || ch == '"' || ch == '\'' || ch == '`' {
			break
		}
		if ch == '(' {
			openParens++
		} else if ch == ')' {
			if openParens == 0 {
				break
			}
			openParens--
		}
		end++
	}

	for end > start {
		switch s[end-1] {
		case '.', ',', ';', ':', '!', '?', ']':
			end--
		default:
			return end
		}
	}
	return end
}
