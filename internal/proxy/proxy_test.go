package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"janusgate/internal/config"
)

type proxyRequestSnapshot struct {
	Method         string
	Path           string
	RawQuery       string
	Host           string
	ForwardedHost  string
	ForwardedProto string
	ForwardedFor   string
	CustomHeader   string
	Body           string
}

func TestNewProxy_ForwardsAndRewritesRequest(t *testing.T) {
	received := make(chan proxyRequestSnapshot, 1)

	upstreamServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "failed to read body", http.StatusInternalServerError)
				return
			}

			received <- proxyRequestSnapshot{
				Method:         r.Method,
				Path:           r.URL.Path,
				RawQuery:       r.URL.RawQuery,
				Host:           r.Host,
				ForwardedHost:  r.Header.Get("X-Forwarded-Host"),
				ForwardedProto: r.Header.Get("X-Forwarded-Proto"),
				ForwardedFor:   r.Header.Get("X-Forwarded-For"),
				CustomHeader:   r.Header.Get("X-Custom-Header"),
				Body:           string(body),
			}

			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("created"))
		}),
	)
	defer upstreamServer.Close()

	// The target has a base path to verify URL rewriting.
	targetURL := upstreamServer.URL + "/backend"

	handler, err := NewProxy(
		targetURL,
		nil,
		config.RetryConfig{},
		nil,
	)

	if err != nil {
		t.Fatalf("failed to create proxy: %v", err)
	}

	proxyServer := httptest.NewServer(handler)
	defer proxyServer.Close()

	req, err := http.NewRequest(
		http.MethodPut,
		proxyServer.URL+"/api/v1/users?active=true&limit=10",
		strings.NewReader("test-payload"),
	)

	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}

	// Simulate a client using its own host name.
	req.Host = "client.example"

	req.Header.Set("X-Custom-Header", "test-value")
	req.Header.Set("Content-Type", "text/plain")

	resp, err := proxyServer.Client().Do(req)

	if err != nil {
		t.Fatalf("request through proxy failed: %v", err)
	}
	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close proxy response body: %v",
					closeErr,
				)
			}
		}
	}()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read proxy response: %v", err)
	}

	if resp.StatusCode != http.StatusCreated {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusCreated,
			resp.StatusCode,
		)
	}

	if string(responseBody) != "created" {
		t.Errorf("expected response body %q, got %q", "created", responseBody)
	}

	var snapshot proxyRequestSnapshot

	select {
	case snapshot = <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive the request")
	}

	if snapshot.Method != http.MethodPut {
		t.Errorf("expected method PUT, got %s", snapshot.Method)
	}

	if snapshot.Path != "/backend/api/v1/users" {
		t.Errorf(
			"expected path %q, got %q",
			"/backend/api/v1/users",
			snapshot.Path,
		)
	}

	if snapshot.RawQuery != "active=true&limit=10" {
		t.Errorf(
			"expected query %q, got %q",
			"active=true&limit=10",
			snapshot.RawQuery,
		)
	}

	expectedUpstreamHost := strings.TrimPrefix(upstreamServer.URL, "http://")

	if snapshot.Host != expectedUpstreamHost {
		t.Errorf(
			"expected upstream host %q, got %q",
			expectedUpstreamHost,
			snapshot.Host,
		)
	}

	if snapshot.ForwardedHost != "client.example" {
		t.Errorf(
			"expected X-Forwarded-Host %q, got %q",
			"client.example",
			snapshot.ForwardedHost,
		)
	}

	if snapshot.ForwardedProto != "http" {
		t.Errorf(
			"expected X-Forwarded-Proto http, got %q",
			snapshot.ForwardedProto,
		)
	}

	if snapshot.ForwardedFor == "" {
		t.Error("expected X-Forwarded-For to be populated")
	}

	if snapshot.CustomHeader != "test-value" {
		t.Errorf(
			"expected custom header %q, got %q",
			"test-value",
			snapshot.CustomHeader,
		)
	}

	if snapshot.Body != "test-payload" {
		t.Errorf(
			"expected request body %q, got %q",
			"test-payload",
			snapshot.Body,
		)
	}
}

func TestNewProxy_ReturnsErrorForInvalidTargetURL(t *testing.T) {
	handler, err := NewProxy(
		"http://[::1",
		nil,
		config.RetryConfig{},
		nil,
	)

	if err == nil {
		t.Fatal("expected error for invalid target URL")
	}

	if handler != nil {
		t.Error("expected nil handler for invalid target URL")
	}
}
