package forge

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nananek/ghetc-connector/internal/httpclient"
)

type handshakeTimeoutError struct{}

func (handshakeTimeoutError) Error() string   { return "net/http: TLS handshake timeout" }
func (handshakeTimeoutError) Timeout() bool   { return true }
func (handshakeTimeoutError) Temporary() bool { return true }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientsUseSharedTransport(t *testing.T) {
	gh, err := NewGitHub(ClientConfig{Name: "github", BaseURL: "https://api.github.com", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if gh.httpClient.Transport != httpclient.Shared() {
		t.Fatal("GitHub client does not use the shared transport")
	}
	gt, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: "https://gitea.example.com/api/v1", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if gt.httpClient.Transport != httpclient.Shared() {
		t.Fatal("Gitea client does not use the shared transport")
	}
}

func TestListRepositoriesRetriesHandshakeTimeout(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			return nil, handshakeTimeoutError{}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("[]")),
			Request:    req,
		}, nil
	})}
	gh, err := NewGitHub(ClientConfig{Name: "github", BaseURL: "https://api.github.com", Token: "tok", HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gh.ListRepositories(context.Background(), ListOptions{}); err != nil {
		t.Fatalf("ListRepositories returned error: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}
