// Package httpclient configures the HTTP transport used for outbound requests
// to forge APIs and Discord.
package httpclient

import (
	"errors"
	"net"
	"net/http"
	"time"
)

const (
	DialTimeout           = 10 * time.Second
	TLSHandshakeTimeout   = 20 * time.Second
	IdleConnTimeout       = 90 * time.Second
	KeepAlive             = 30 * time.Second
	ExpectContinueTimeout = time.Second
	MaxIdleConns          = 100
	MaxIdleConnsPerHost   = 16
	RetryBackoff          = 250 * time.Millisecond
)

var shared = NewTransport()

// Shared returns the process-wide outbound transport. It is shared across
// providers and Discord so their connection pools are not tied to
// http.DefaultTransport.
func Shared() *http.Transport { return shared }

// NewTransport returns a dedicated transport with explicit dial and TLS
// handshake timeouts and enough idle connections per host to reuse connections
// across concurrent requests.
func NewTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   DialTimeout,
			KeepAlive: KeepAlive,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          MaxIdleConns,
		MaxIdleConnsPerHost:   MaxIdleConnsPerHost,
		IdleConnTimeout:       IdleConnTimeout,
		TLSHandshakeTimeout:   TLSHandshakeTimeout,
		ExpectContinueTimeout: ExpectContinueTimeout,
	}
}

// DoWithRetry sends req and retries idempotent requests once after a timeout.
func DoWithRetry(client *http.Client, req *http.Request) (*http.Response, error) {
	attempts := 1
	if (req.Method == http.MethodGet || req.Method == http.MethodHead) && (req.Body == nil || req.GetBody != nil) {
		attempts = 2
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		attemptReq := req
		if attempt > 0 {
			attemptReq = req.Clone(req.Context())
		}
		resp, err := client.Do(attemptReq)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if attempt+1 >= attempts || req.Context().Err() != nil || !isRetryableTimeout(err) {
			return nil, err
		}
		timer := time.NewTimer(RetryBackoff)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func isRetryableTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
