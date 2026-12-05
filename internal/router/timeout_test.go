package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"janusgate/internal/config"
)

func TestRouter_TimeoutCancelsUpstreamRequest(t *testing.T) {
	const timeoutDuration = 50 * time.Millisecond

	upstreamStarted := make(chan struct{})
	upstreamCanceled := make(chan struct{})

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(upstreamStarted)

			<-r.Context().Done()

			close(upstreamCanceled)
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"timeout-route",
		"/api",
		"prefix",
		server.URL,
	)

	route.Timeout = timeoutDuration

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	select {
	case <-upstreamStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was never started")
	}

	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not canceled after timeout")
	}

	if recorder.Code != http.StatusGatewayTimeout {
		t.Errorf(
			"expected status 504, got %d",
			recorder.Code,
		)
	}

	var response ErrorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}

	if response.Error != "Gateway Timeout" {
		t.Errorf(
			"expected Gateway Timeout, got %q",
			response.Error,
		)
	}

	if response.Code != http.StatusGatewayTimeout {
		t.Errorf(
			"expected code 504, got %d",
			response.Code,
		)
	}
}

func TestRouter_TimeoutAllowsFastRequests(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("fast-response"))
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"fast-route",
		"/api",
		"prefix",
		server.URL,
	)

	route.Timeout = time.Second

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusOK {
		t.Errorf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	if recorder.Body.String() != "fast-response" {
		t.Errorf(
			"expected body %q, got %q",
			"fast-response",
			recorder.Body.String(),
		)
	}
}

func TestRouter_ZeroOrNegativeTimeoutDoesNotAddDeadline(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
	}{
		{
			name:    "zero timeout",
			timeout: 0,
		},
		{
			name:    "negative timeout",
			timeout: -time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deadlineReceived := make(chan bool, 1)

			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, hasDeadline := r.Context().Deadline()
					deadlineReceived <- hasDeadline

					w.WriteHeader(http.StatusOK)
				}),
			)
			defer server.Close()

			route := newRouterTestRoute(
				"no-timeout-route",
				"/api",
				"prefix",
				server.URL,
			)

			route.Timeout = tt.timeout

			router := NewRouter(
				[]config.RouteConfig{route},
				nil,
				nil,
				nil,
			)

			recorder := performRouterRequest(
				router,
				http.MethodGet,
				"/api/users",
			)

			if recorder.Code != http.StatusOK {
				t.Fatalf(
					"expected status 200, got %d",
					recorder.Code,
				)
			}

			select {
			case hasDeadline := <-deadlineReceived:
				if hasDeadline {
					t.Error("expected request without deadline")
				}

			case <-time.After(time.Second):
				t.Fatal("upstream did not receive request")
			}
		})
	}
}
