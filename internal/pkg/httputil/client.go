package httputil

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	// DefaultMaxBodyBytes caps external API responses to protect the <100 MiB RAM budget.
	DefaultMaxBodyBytes int64 = 2 << 20 // 2 MiB
)

// NewLowMemClient returns an HTTP client configured with conservative timeouts and small idle pools.
func NewLowMemClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
}

// ReadBounded reads at most maxBytes+1 bytes from r and returns an error if truncated.
func ReadBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read bounded body: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds limit of %d bytes", maxBytes)
	}
	return data, nil
}
