package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"janusgate/internal/upstream"
)

type passiveRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f passiveRoundTripperFunc) RoundTrip(
	req *http.Request,
) (*http.Response, error) {
	return f(req)
}

func newPassiveHealthTestResponse(
	req *http.Request,
	statusCode int,
) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("upstream response")),
		Request:    req,
	}
}

func newPassiveHealthTestRegistry(
	targetURL string,
	healthy bool,
) *upstream.Registry {
	reg := upstream.NewRegistry()
	reg.RegisterServer("test-route", targetURL, 1)

	if !healthy {
		reg.SetHealth(targetURL, false)
	}

	return reg
}

func TestPassiveHealthTransport_RoundTripErrorMarksServerUnhealthy(t *testing.T) {
	targetURL := "http://upstream.test"
	reg := newPassiveHealthTestRegistry(targetURL, true)

	upstreamErr := errors.New("connection refused")

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return nil, upstreamErr
		},
	)

	transport := NewPassiveHealthTransport(base, targetURL, reg)

	req := httptest.NewRequest(http.MethodGet, targetURL+"/users", nil)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf("expected upstream error %v, got %v", upstreamErr, err)
	}

	if reg.IsHealthy(targetURL) {
		t.Error("expected upstream to be marked unhealthy")
	}
}

func TestPassiveHealthTransport_ServerErrorMarksServerUnhealthy(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{
			name:       "Internal Server Error",
			statusCode: http.StatusInternalServerError,
		},
		{
			name:       "Bad Gateway",
			statusCode: http.StatusBadGateway,
		},
		{
			name:       "Service Unavailable",
			statusCode: http.StatusServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetURL := "http://upstream.test"
			reg := newPassiveHealthTestRegistry(targetURL, true)

			base := passiveRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return newPassiveHealthTestResponse(
						req,
						tt.statusCode,
					), nil
				},
			)

			transport := NewPassiveHealthTransport(base, targetURL, reg)

			req := httptest.NewRequest(http.MethodGet, targetURL+"/users", nil)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			defer func() {
				if resp.Body != nil {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}
			}()

			if resp.StatusCode != tt.statusCode {
				t.Errorf(
					"expected status %d, got %d",
					tt.statusCode,
					resp.StatusCode,
				)
			}

			if reg.IsHealthy(targetURL) {
				t.Error("expected upstream to be marked unhealthy")
			}
		})
	}
}

func TestPassiveHealthTransport_SuccessMarksServerHealthy(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{
			name:       "OK",
			statusCode: http.StatusOK,
		},
		{
			name:       "No Content",
			statusCode: http.StatusNoContent,
		},
		{
			name:       "Found",
			statusCode: http.StatusFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetURL := "http://upstream.test"
			reg := newPassiveHealthTestRegistry(targetURL, false)

			base := passiveRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return newPassiveHealthTestResponse(
						req,
						tt.statusCode,
					), nil
				},
			)

			transport := NewPassiveHealthTransport(base, targetURL, reg)

			req := httptest.NewRequest(http.MethodGet, targetURL+"/users", nil)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			defer func() {
				if resp.Body != nil {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}
			}()

			if !reg.IsHealthy(targetURL) {
				t.Error("expected upstream to be marked healthy")
			}
		})
	}
}

func TestPassiveHealthTransport_ClientErrorPreservesHealth(t *testing.T) {
	tests := []struct {
		name          string
		statusCode    int
		initialHealth bool
	}{
		{
			name:          "Bad Request with healthy server",
			statusCode:    http.StatusBadRequest,
			initialHealth: true,
		},
		{
			name:          "Unauthorized with healthy server",
			statusCode:    http.StatusUnauthorized,
			initialHealth: true,
		},
		{
			name:          "Too Many Requests with unhealthy server",
			statusCode:    http.StatusTooManyRequests,
			initialHealth: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetURL := "http://upstream.test"
			reg := newPassiveHealthTestRegistry(targetURL, tt.initialHealth)

			base := passiveRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return newPassiveHealthTestResponse(
						req,
						tt.statusCode,
					), nil
				},
			)

			transport := NewPassiveHealthTransport(base, targetURL, reg)

			req := httptest.NewRequest(http.MethodGet, targetURL+"/users", nil)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			defer func() {
				if resp.Body != nil {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}
			}()

			if got := reg.IsHealthy(targetURL); got != tt.initialHealth {
				t.Errorf(
					"expected health state %v, got %v",
					tt.initialHealth,
					got,
				)
			}
		})
	}
}

func TestPassiveHealthTransport_NilRegistryPassesThrough(t *testing.T) {
	upstreamErr := errors.New("upstream unavailable")

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return nil, upstreamErr
		},
	)

	transport := NewPassiveHealthTransport(
		base,
		"http://upstream.test",
		nil,
	)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://upstream.test/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close unexpected response body: %v", closeErr)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf("expected original error, got %v", err)
	}
}

func TestPassiveHealthTransport_NilBaseUsesDefaultTransport(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	reg := newPassiveHealthTestRegistry(server.URL, true)

	transport := NewPassiveHealthTransport(
		nil,
		server.URL,
		reg,
	)

	req := httptest.NewRequest(http.MethodGet, server.URL+"/users", nil)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close response body: %v",
					closeErr,
				)
			}
		}
	}()

	if resp.StatusCode != http.StatusOK {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusOK,
			resp.StatusCode,
		)
	}

	if !reg.IsHealthy(server.URL) {
		t.Error("expected upstream to remain healthy")
	}
}
