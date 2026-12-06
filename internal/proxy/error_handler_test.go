package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"testing"
	"time"

	"janusgate/internal/circuitbreaker"
	"janusgate/internal/config"
	"janusgate/internal/upstream"
)

func newProxyForErrorHandlerTest(
	t *testing.T,
	reg *upstream.Registry,
) *httputil.ReverseProxy {
	t.Helper()

	handler, err := NewProxy(
		"http://upstream.example",
		nil,
		config.RetryConfig{},
		reg,
	)

	if err != nil {
		t.Fatalf("failed to create proxy: %v", err)
	}

	proxyHandler, ok := handler.(*httputil.ReverseProxy)
	if !ok {
		t.Fatal("expected *httputil.ReverseProxy")
	}

	return proxyHandler
}

func TestProxy_ErrorHandlerMapsErrorsCorrectly(t *testing.T) {
	tests := []struct {
		name            string
		err             error
		contextDeadline bool
		expectedStatus  int
		expectedError   string
		expectedMessage string
	}{
		{
			name:            "gateway timeout from transport error",
			err:             context.DeadlineExceeded,
			expectedStatus:  http.StatusGatewayTimeout,
			expectedError:   "Gateway Timeout",
			expectedMessage: "Upstream service failed to respond within configured timeout.",
		},
		{
			name:            "gateway timeout from request context",
			err:             errors.New("request failed"),
			contextDeadline: true,
			expectedStatus:  http.StatusGatewayTimeout,
			expectedError:   "Gateway Timeout",
			expectedMessage: "Upstream service failed to respond within configured timeout.",
		},
		{
			name:            "circuit breaker open",
			err:             circuitbreaker.ErrCircuitOpen,
			expectedStatus:  http.StatusServiceUnavailable,
			expectedError:   "Service Unavailable",
			expectedMessage: "Upstream service is temporarily unavailable due to high failure rate.",
		},
		{
			name:            "generic upstream error",
			err:             errors.New("connection refused"),
			expectedStatus:  http.StatusBadGateway,
			expectedError:   "Bad Gateway",
			expectedMessage: "Failed to reach upstream server.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetURL := "http://upstream.example"

			reg := upstream.NewRegistry()
			reg.RegisterServer("test-route", targetURL, 1)

			proxyHandler := newProxyForErrorHandlerTest(t, reg)

			req := httptest.NewRequest(
				http.MethodGet,
				"/api/v1/users",
				nil,
			)

			if tt.contextDeadline {
				ctx, cancel := context.WithDeadline(
					req.Context(),
					time.Now().Add(-time.Second),
				)
				defer cancel()

				req = req.WithContext(ctx)
			}

			recorder := httptest.NewRecorder()

			proxyHandler.ErrorHandler(
				recorder,
				req,
				tt.err,
			)

			if recorder.Code != tt.expectedStatus {
				t.Errorf(
					"expected status %d, got %d",
					tt.expectedStatus,
					recorder.Code,
				)
			}

			if got := recorder.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf(
					"expected Content-Type application/json, got %q",
					got,
				)
			}

			var response ErrorResponse

			if err := json.Unmarshal(
				recorder.Body.Bytes(),
				&response,
			); err != nil {
				t.Fatalf("failed to decode error response: %v", err)
			}

			if response.Error != tt.expectedError {
				t.Errorf(
					"expected error %q, got %q",
					tt.expectedError,
					response.Error,
				)
			}

			if response.Message != tt.expectedMessage {
				t.Errorf(
					"expected message %q, got %q",
					tt.expectedMessage,
					response.Message,
				)
			}

			if response.Path != "/api/v1/users" {
				t.Errorf(
					"expected path /api/v1/users, got %q",
					response.Path,
				)
			}

			if response.Code != tt.expectedStatus {
				t.Errorf(
					"expected response code %d, got %d",
					tt.expectedStatus,
					response.Code,
				)
			}

			if response.Timestamp.IsZero() {
				t.Error("expected non-zero error timestamp")
			}

			if !reg.IsHealthy(targetURL) {
				t.Error("expected error handler not to change upstream health")
			}
		})
	}
}

func TestProxy_ErrorHandlerWorksWithoutRegistry(t *testing.T) {
	proxyHandler := newProxyForErrorHandlerTest(t, nil)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	recorder := httptest.NewRecorder()

	proxyHandler.ErrorHandler(
		recorder,
		req,
		errors.New("connection refused"),
	)

	if recorder.Code != http.StatusBadGateway {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusBadGateway,
			recorder.Code,
		)
	}

	var response ErrorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if response.Error != "Bad Gateway" {
		t.Errorf("expected Bad Gateway, got %q", response.Error)
	}
}
