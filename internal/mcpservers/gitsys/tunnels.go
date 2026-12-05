package gitsys

import (
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

const maxTunnelLogTailBytes int64 = 64 * 1024

var tryCloudflareRegex = regexp.MustCompile(`https://[-a-z0-9.]+\.trycloudflare\.com`)

// TunnelReport summarizes currently active Cloudflare Quick Tunnel URLs.
type TunnelReport struct {
	Tunnels   map[string]string `json:"tunnels"`
	Errors    map[string]string `json:"errors,omitempty"`
	CheckedAt string            `json:"checked_at"`
}

// DefaultTunnelPaths matches homeserver310306 tunnel log locations.
func DefaultTunnelPaths() map[string]string {
	return map[string]string{
		"wavelink":  "/home/stephen/quick-tunnel.log",
		"memostack": "/home/stephen/memostack/quick-tunnel.log",
		"nodepilot": "/home/stephen/nodepilot/quick-tunnel.log",
		"harness":   "/home/stephen/harness-agent-tunnel.log",
	}
}

// ParseTunnelLogEnv parses "name=path,name2=path2" into a path map.
func ParseTunnelLogEnv(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return DefaultTunnelPaths()
	}
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if len(out) == 0 {
		return DefaultTunnelPaths()
	}
	return out
}

// ReadTunnelURLs extracts the latest trycloudflare.com URL from each configured log file.
func ReadTunnelURLs(paths map[string]string) TunnelReport {
	rep := TunnelReport{
		Tunnels:   make(map[string]string, len(paths)),
		CheckedAt: time.Now().Format(time.RFC3339),
	}
	errs := make(map[string]string)

	for name, path := range paths {
		data, err := readTailBytes(path, maxTunnelLogTailBytes)
		if err != nil {
			errs[name] = err.Error()
			continue
		}
		matches := tryCloudflareRegex.FindAllString(string(data), -1)
		if len(matches) == 0 {
			errs[name] = "no trycloudflare.com URL found in log"
			continue
		}
		rep.Tunnels[name] = matches[len(matches)-1]
	}
	if len(errs) > 0 {
		rep.Errors = errs
	}
	return rep
}

func readTailBytes(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}
