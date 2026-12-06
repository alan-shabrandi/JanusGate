package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

// A single transport error must not immediately mark
// an otherwise healthy upstream as unhealthy.
func TestPassiveHealthTransport_SingleTransportErrorPreservesHealth(t *testing.T) {
	targetURL := "http://upstream.test"
	reg := newPassiveHealthTestRegistry(targetURL, true)

	upstreamErr := errors.New("connection refused")

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return nil, upstreamErr
		},
	)

	transport := NewPassiveHealthTransport(base, targetURL, reg)

	req := httptest.NewRequest(
		http.MethodGet,
		targetURL+"/users",
		nil,
	)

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

		t.Fatalf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf(
			"expected upstream error %v, got %v",
			upstreamErr,
			err,
		)
	}

	if !reg.IsHealthy(targetURL) {
		t.Error(
			"a single transport error must not mark the upstream unhealthy",
		)
	}
}

// A single 5xx response must not immediately mark
// an otherwise healthy upstream as unhealthy.
func TestPassiveHealthTransport_SingleServerErrorPreservesHealth(t *testing.T) {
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

			req := httptest.NewRequest(
				http.MethodGet,
				targetURL+"/users",
				nil,
			)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			if resp.Body != nil {
				defer func() {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}()
			}

			if resp.StatusCode != tt.statusCode {
				t.Errorf(
					"expected status %d, got %d",
					tt.statusCode,
					resp.StatusCode,
				)
			}

			if !reg.IsHealthy(targetURL) {
				t.Error(
					"a single 5xx response must not mark the upstream unhealthy",
				)
			}
		})
	}
}

// Passive success must not recover an upstream that
// has already been marked unhealthy.
func TestPassiveHealthTransport_SuccessDoesNotRecoverUnhealthyServer(t *testing.T) {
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

			req := httptest.NewRequest(
				http.MethodGet,
				targetURL+"/users",
				nil,
			)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			if resp.Body != nil {
				defer func() {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}()
			}

			if !reg.IsHealthy(targetURL) == false {
				// This branch intentionally remains empty.
				// The actual expectation is checked below.
			}

			if reg.IsHealthy(targetURL) {
				t.Error(
					"passive success must not recover an unhealthy upstream",
				)
			}
		})
	}
}

// HTTP 4xx responses must preserve the current health state.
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
			reg := newPassiveHealthTestRegistry(
				targetURL,
				tt.initialHealth,
			)

			base := passiveRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return newPassiveHealthTestResponse(
						req,
						tt.statusCode,
					), nil
				},
			)

			transport := NewPassiveHealthTransport(base, targetURL, reg)

			req := httptest.NewRequest(
				http.MethodGet,
				targetURL+"/users",
				nil,
			)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			if resp.Body != nil {
				defer func() {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close response body: %v",
							closeErr,
						)
					}
				}()
			}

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
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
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

	req := httptest.NewRequest(
		http.MethodGet,
		server.URL+"/users",
		nil,
	)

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

// Context cancellation and deadline expiration must not
// change the health state of an otherwise healthy upstream.
func TestPassiveHealthTransport_ContextErrorsDoNotChangeHealth(t *testing.T) {
	tests := []struct {
		name        string
		upstreamErr error
		newContext  func() (context.Context, context.CancelFunc)
	}{
		{
			name:        "context canceled",
			upstreamErr: context.Canceled,
			newContext: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
		},
		{
			name:        "context deadline exceeded",
			upstreamErr: context.DeadlineExceeded,
			newContext: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(
					context.Background(),
					time.Now().Add(-time.Second),
				)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetURL := "http://upstream.test"
			reg := newPassiveHealthTestRegistry(targetURL, true)

			base := passiveRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return nil, tt.upstreamErr
				},
			)

			transport := NewPassiveHealthTransport(base, targetURL, reg)

			ctx, cancel := tt.newContext()
			defer cancel()

			req := httptest.NewRequest(
				http.MethodGet,
				targetURL+"/users",
				nil,
			).WithContext(ctx)

			resp, err := transport.RoundTrip(req)

			if resp != nil {
				if resp.Body != nil {
					_ = resp.Body.Close()
				}

				t.Fatal("expected nil response")
			}

			if !errors.Is(err, tt.upstreamErr) {
				t.Fatalf(
					"expected error %v, got %v",
					tt.upstreamErr,
					err,
				)
			}

			if !reg.IsHealthy(targetURL) {
				t.Error(
					"context error must not mark a healthy upstream unhealthy",
				)
			}
		})
	}
}

// Three consecutive 5xx responses must be required
// before marking a healthy upstream as unhealthy.
func TestPassiveHealthTransport_RequiresConsecutiveFailuresToMarkServerUnhealthy(t *testing.T) {
	targetURL := "http://upstream.test"
	reg := newPassiveHealthTestRegistry(targetURL, true)

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return newPassiveHealthTestResponse(
				req,
				http.StatusServiceUnavailable,
			), nil
		},
	)

	transport := NewPassiveHealthTransport(base, targetURL, reg)

	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(
			http.MethodGet,
			targetURL+"/users",
			nil,
		)

		resp, err := transport.RoundTrip(req)

		if err != nil {
			t.Fatalf("failure %d: unexpected error: %v", i, err)
		}

		if resp == nil {
			t.Fatalf("failure %d: expected HTTP response", i)
		}

		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failure %d: failed to close response body: %v",
					i,
					closeErr,
				)
			}
		}

		wantHealthy := i < 3

		if got := reg.IsHealthy(targetURL); got != wantHealthy {
			t.Fatalf(
				"after failure %d: expected healthy=%v, got %v",
				i,
				wantHealthy,
				got,
			)
		}
	}
}

// A successful response between failures must reset
// the consecutive passive failure counter.
func TestPassiveHealthTransport_SuccessResetsFailureStreak(t *testing.T) {
	targetURL := "http://upstream.test"
	reg := newPassiveHealthTestRegistry(targetURL, true)

	statusCodes := []int{
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
		http.StatusOK,
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
	}

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			if len(statusCodes) == 0 {
				t.Fatal("unexpected additional upstream request")
			}

			status := statusCodes[0]
			statusCodes = statusCodes[1:]

			return newPassiveHealthTestResponse(req, status), nil
		},
	)

	transport := NewPassiveHealthTransport(base, targetURL, reg)

	for i, statusCode := range []int{
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
		http.StatusOK,
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
	} {
		req := httptest.NewRequest(
			http.MethodGet,
			targetURL+"/users",
			nil,
		)

		resp, err := transport.RoundTrip(req)

		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i+1, err)
		}

		if resp == nil {
			t.Fatalf("request %d: expected response", i+1)
		}

		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"request %d: failed to close response body: %v",
					i+1,
					closeErr,
				)
			}
		}

		if resp.StatusCode != statusCode {
			t.Errorf(
				"request %d: expected status %d, got %d",
				i+1,
				statusCode,
				resp.StatusCode,
			)
		}

		wantHealthy := i < 5

		if got := reg.IsHealthy(targetURL); got != wantHealthy {
			t.Fatalf(
				"after request %d: expected healthy=%v, got %v",
				i+1,
				wantHealthy,
				got,
			)
		}
	}
}

func TestPassiveHealthTransport_ClientErrorDoesNotResetFailureStreak(t *testing.T) {
	targetURL := "http://upstream.test"
	reg := newPassiveHealthTestRegistry(targetURL, true)

	statusCodes := []int{
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
		http.StatusNotFound,
		http.StatusServiceUnavailable,
		http.StatusServiceUnavailable,
	}

	call := 0

	base := passiveRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			status := statusCodes[call]
			call++

			return newPassiveHealthTestResponse(req, status), nil
		},
	)

	transport := NewPassiveHealthTransport(base, targetURL, reg)

	for i, statusCode := range statusCodes {
		req := httptest.NewRequest(
			http.MethodGet,
			targetURL+"/users",
			nil,
		)

		resp, err := transport.RoundTrip(req)

		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i+1, err)
		}

		if resp == nil {
			t.Fatalf("request %d: expected response", i+1)
		}

		if resp.Body != nil {
			_ = resp.Body.Close()
		}

		if resp.StatusCode != statusCode {
			t.Fatalf(
				"request %d: expected status %d, got %d",
				i+1,
				statusCode,
				resp.StatusCode,
			)
		}

		wantHealthy := i < 3

		if got := reg.IsHealthy(targetURL); got != wantHealthy {
			t.Fatalf(
				"after request %d (status %d): expected healthy=%v, got %v",
				i+1,
				statusCode,
				wantHealthy,
				got,
			)
		}
	}
}
