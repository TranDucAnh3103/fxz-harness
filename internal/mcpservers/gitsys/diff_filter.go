package gitsys

import (
	"path/filepath"
	"strings"
)

const (
	defaultMaxFileLines = 120
	defaultMaxDiffBytes = 12000
)

// FilteredDiff holds the token-budgeted PR diff and lists of skipped files.
type FilteredDiff struct {
	FilesIncluded []string `json:"files_included"`
	OmittedFiles  []string `json:"omitted_files,omitempty"`
	Truncated     bool     `json:"truncated"`
	DiffText      string   `json:"diff_text"`
}

// FilterUnifiedDiff strips lockfiles/minified/binary files and enforces per-file line & total byte caps.
func FilterUnifiedDiff(rawDiff string, maxBytes int) FilteredDiff {
	if maxBytes <= 0 {
		maxBytes = defaultMaxDiffBytes
	}

	sections := splitDiffSections(rawDiff)
	var out FilteredDiff
	var b strings.Builder

	for _, sec := range sections {
		filename := extractDiffFilename(sec)
		if filename == "" {
			continue
		}
		if isIgnoredDiffFile(filename) {
			out.OmittedFiles = append(out.OmittedFiles, filename+" (ignored)")
			continue
		}

		capped, lineTrunc := capSectionLines(sec, defaultMaxFileLines)
		if lineTrunc {
			out.Truncated = true
		}

		if b.Len()+len(capped)+1 > maxBytes {
			out.Truncated = true
			out.OmittedFiles = append(out.OmittedFiles, filename+" (budget)")
			continue
		}

		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(capped)
		out.FilesIncluded = append(out.FilesIncluded, filename)
	}

	out.DiffText = b.String()
	return out
}

func splitDiffSections(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var sections []string
	var cur []string

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			if len(cur) > 0 {
				sections = append(sections, strings.Join(cur, "\n"))
			}
			cur = []string{line}
			continue
		}
		if len(cur) > 0 || strings.TrimSpace(line) != "" {
			cur = append(cur, line)
		}
	}
	if len(cur) > 0 {
		sections = append(sections, strings.Join(cur, "\n"))
	}
	return sections
}

func extractDiffFilename(section string) string {
	firstLine, _, _ := strings.Cut(section, "\n")
	if strings.HasPrefix(firstLine, "diff --git ") {
		parts := strings.Fields(firstLine)
		if len(parts) >= 4 {
			return strings.TrimPrefix(parts[3], "b/")
		}
	}
	return "patch"
}

func isIgnoredDiffFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "go.sum", "cargo.lock", "poetry.lock", "composer.lock":
		return true
	}
	lower := strings.ToLower(path)
	if strings.HasPrefix(lower, "vendor/") || strings.HasPrefix(lower, "dist/") || strings.HasPrefix(lower, "node_modules/") {
		return true
	}
	for _, ext := range []string{".min.js", ".min.css", ".map", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".zip", ".exe", ".bin"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func capSectionLines(sec string, maxLines int) (string, bool) {
	lines := strings.Split(sec, "\n")
	if len(lines) <= maxLines {
		return sec, false
	}
	kept := append([]string{}, lines[:maxLines]...)
	kept = append(kept, "... [file diff truncated]")
	return strings.Join(kept, "\n"), true
}
