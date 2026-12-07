package httputil

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// DefaultMaxBodyBytes caps external API responses to protect the <100 MiB RAM budget.
	DefaultMaxBodyBytes int64 = 2 << 20 // 2 MiB
)

var (
	sharedTransportOnce sync.Once
	sharedTransport     *http.Transport
)

// SharedLowMemTransport returns a process-wide pooled HTTP transport tuned for low-RAM hosts.
func SharedLowMemTransport() *http.Transport {
	sharedTransportOnce.Do(func() {
		sharedTransport = &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 6,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 5 * time.Second,
		}
	})
	return sharedTransport
}

// NewLowMemClient returns an HTTP client sharing the low-memory connection pool with conservative timeouts.
func NewLowMemClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: SharedLowMemTransport(),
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
