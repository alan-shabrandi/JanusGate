package router

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"janusgate/internal/config"
)

func TestRouter_CircuitBreakerDisabled(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}),
	)
	defer server.Close()

	route := newRouterTestRoute("user-service", "/api/v1/users", "prefix", server.URL)
	route.CircuitBreaker.Enabled = false

	router := NewRouter([]config.RouteConfig{route}, nil, nil, nil)

	for i := 1; i <= 6; i++ {
		recorder := performRouterRequest(router, http.MethodGet, "/api/v1/users")

		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("request %d: expected status 500, got %d", i, recorder.Code)
		}
	}

	if upstreamCalls.Load() != 6 {
		t.Errorf("expected 6 upstream calls, got %d", upstreamCalls.Load())
	}
}

func TestRouter_CircuitBreakerEnabled(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}),
	)
	defer server.Close()

	route := newRouterTestRoute("user-service", "/api/v1/users", "prefix", server.URL)
	route.CircuitBreaker.Enabled = true
	route.CircuitBreaker.MaxRequests = 1

	router := NewRouter([]config.RouteConfig{route}, nil, nil, nil)

	for i := 1; i <= 6; i++ {
		want := http.StatusInternalServerError
		if i == 6 {
			want = http.StatusServiceUnavailable
		}

		recorder := performRouterRequest(router, http.MethodGet, "/api/v1/users")

		if recorder.Code != want {
			t.Errorf("request %d: expected status %d, got %d", i, want, recorder.Code)
		}
	}

	if upstreamCalls.Load() != 5 {
		t.Errorf("expected 5 upstream calls, got %d", upstreamCalls.Load())
	}
}

func TestRouter_CircuitBreakerIsIndependentPerRoute(t *testing.T) {
	var enabledCalls atomic.Int32
	var disabledCalls atomic.Int32

	enabledServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			enabledCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}),
	)
	defer enabledServer.Close()

	disabledServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			disabledCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}),
	)
	defer disabledServer.Close()

	enabledRoute := newRouterTestRoute("user-service", "/api/v1/users", "prefix", enabledServer.URL)
	enabledRoute.CircuitBreaker.Enabled = true
	enabledRoute.CircuitBreaker.MaxRequests = 1

	disabledRoute := newRouterTestRoute("order-service", "/api/v1/orders", "prefix", disabledServer.URL)
	disabledRoute.CircuitBreaker.Enabled = false

	router := NewRouter([]config.RouteConfig{enabledRoute, disabledRoute}, nil, nil, nil)

	for i := 1; i <= 6; i++ {
		want := http.StatusInternalServerError
		if i == 6 {
			want = http.StatusServiceUnavailable
		}

		recorder := performRouterRequest(router, http.MethodGet, "/api/v1/users")
		if recorder.Code != want {
			t.Errorf("enabled route, request %d: expected status %d, got %d", i, want, recorder.Code)
		}

		recorder = performRouterRequest(router, http.MethodGet, "/api/v1/orders")
		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("disabled route, request %d: expected status 500, got %d", i, recorder.Code)
		}
	}

	if enabledCalls.Load() != 5 {
		t.Errorf("expected 5 calls on enabled route, got %d", enabledCalls.Load())
	}

	if disabledCalls.Load() != 6 {
		t.Errorf("expected 6 calls on disabled route, got %d", disabledCalls.Load())
	}
}

func TestCircuitBreakerConfig(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		maxRequests int
		wantNil     bool
		wantMax     uint32
	}{
		{name: "disabled returns nil", enabled: false, maxRequests: 5, wantNil: true},
		{name: "uses route value", enabled: true, maxRequests: 3, wantMax: 3},
		{name: "zero falls back to one", enabled: true, maxRequests: 0, wantMax: 1},
		{name: "negative falls back to one", enabled: true, maxRequests: -1, wantMax: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var route config.RouteConfig
			route.CircuitBreaker.Enabled = tt.enabled
			route.CircuitBreaker.MaxRequests = tt.maxRequests

			got := circuitBreakerConfig(route)

			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}

			if got == nil {
				t.Fatal("expected a config, got nil")
			}

			if got.MaxRequests != tt.wantMax {
				t.Errorf("expected MaxRequests %d, got %d", tt.wantMax, got.MaxRequests)
			}
		})
	}
}
