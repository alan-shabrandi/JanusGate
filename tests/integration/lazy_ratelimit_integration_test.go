package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"janusgate/internal/config"
	"janusgate/internal/ratelimit"
	"janusgate/internal/router"
	"janusgate/internal/upstream"
)

func TestLazyRedisLimiterHotReload(t *testing.T) {
	// Start a real Redis instance using Testcontainers.
	env := SetupTestEnv(t)

	// Start mock upstream.
	mockUpstream := NewMockUpstream(t)

	// Create lazy limiter without connecting to Redis.
	limiter := ratelimit.NewLazyRedisLimiter(
		config.RedisConfig{
			Addr: env.RedisAddr,
		},
	)

	defer func() {
		if err := limiter.Close(); err != nil {
			t.Errorf("Failed to close Redis limiter: %v", err)
		}
	}()

	initialRoutes := []config.RouteConfig{
		{
			ID:         "lazy-rate-limit-service",
			PathPrefix: "/api/v1/lazy",
			MatchType:  "prefix",
			Timeout:    2 * time.Second,
			LBStrategy: "round_robin",

			RateLimit: config.RateLimitConfig{
				Enabled: false,
			},

			Upstreams: []config.UpstreamConfig{
				{
					URL:    mockUpstream.URL,
					Weight: 1,
				},
			},
		},
	}

	registry := upstream.NewRegistry()

	// Initialize router without rate limiting.
	rt := router.NewRouter(
		initialRoutes,
		nil,
		registry,
		limiter,
	)

	server := httptest.NewServer(rt)
	defer server.Close()

	clientIP := "192.0.2.123"

	sendRequest := func() int {
		t.Helper()

		req, err := http.NewRequest(
			http.MethodGet,
			server.URL+"/api/v1/lazy/ping",
			nil,
		)
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		req.Header.Set("X-Forwarded-For", clientIP)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Request failed: %v", err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Errorf("Failed to close response body: %v", err)
			}
		}()

		return resp.StatusCode
	}

	// Verify Redis has not been initialized.
	t.Run("Redis should remain uninitialized", func(t *testing.T) {
		_, _, err := limiter.Allow(
			context.Background(),
			"initialization-probe",
			10,
			time.Second,
		)

		if err == nil {
			t.Fatal("Expected limiter to be uninitialized")
		}

		if !strings.Contains(err.Error(), "not initialized") {
			t.Fatalf("Unexpected error: %v", err)
		}
	})

	// Verify requests work without Redis and rate limiting.
	t.Run("Requests should work without rate limiting", func(t *testing.T) {
		status := sendRequest()

		if status != http.StatusOK {
			t.Fatalf(
				"Expected 200 OK without rate limiting, got %d",
				status,
			)
		}
	})

	// Simulate configuration reload by enabling rate limiting.
	t.Run("Enable rate limiting through reload", func(t *testing.T) {
		updatedRoutes := make([]config.RouteConfig, len(initialRoutes))
		copy(updatedRoutes, initialRoutes)

		updatedRoutes[0].RateLimit = config.RateLimitConfig{
			Enabled:           true,
			RequestsPerSecond: 1,
		}

		if !config.HasEnabledRateLimit(updatedRoutes) {
			t.Fatal("Expected updated routes to require Redis")
		}

		// Redis must initialize before activating the new route.
		if err := limiter.EnsureInitialized(); err != nil {
			t.Fatalf("Failed to initialize Redis: %v", err)
		}

		// Apply the updated routing table.
		if err := rt.LoadRoutes(updatedRoutes); err != nil {
			t.Fatalf("Failed to reload routes: %v", err)
		}

		// First request should be allowed.
		status := sendRequest()

		if status != http.StatusOK {
			t.Fatalf(
				"First request: expected 200 OK, got %d",
				status,
			)
		}

		// Second immediate request should exceed the limit.
		status = sendRequest()

		if status != http.StatusTooManyRequests {
			t.Fatalf(
				"Second request: expected 429 Too Many Requests, got %d",
				status,
			)
		}
	})

	// Verify that the limiter stays initialized.
	t.Run("Redis remains initialized", func(t *testing.T) {
		allowed, _, err := limiter.Allow(
			context.Background(),
			"another-client",
			1,
			time.Second,
		)

		if err != nil {
			t.Fatalf("Expected initialized Redis limiter: %v", err)
		}

		if !allowed {
			t.Fatal("Expected request to be allowed")
		}
	})
}

func TestRedisUnavailableKeepsPreviousRoutes(t *testing.T) {
	// Two upstreams allow us to identify which routing
	// configuration is currently active.
	oldUpstream := NewMockUpstream(t)
	newUpstream := NewMockUpstream(t)

	// Port zero guarantees that no Redis server is listening
	// on this address.
	limiter := ratelimit.NewLazyRedisLimiter(
		config.RedisConfig{
			Addr: "127.0.0.1:0",
		},
	)

	defer func() {
		if err := limiter.Close(); err != nil {
			t.Errorf("Failed to close limiter: %v", err)
		}
	}()

	initialRoutes := []config.RouteConfig{
		{
			ID:         "lazy-service",
			PathPrefix: "/api/v1/lazy",
			MatchType:  "prefix",
			Timeout:    2 * time.Second,
			LBStrategy: "round_robin",
			RateLimit: config.RateLimitConfig{
				Enabled: false,
			},
			Upstreams: []config.UpstreamConfig{
				{
					URL:    oldUpstream.URL,
					Weight: 1,
				},
			},
		},
	}

	registry := upstream.NewRegistry()

	rt := router.NewRouter(
		initialRoutes,
		nil,
		registry,
		limiter,
	)

	server := httptest.NewServer(rt)
	defer server.Close()

	sendRequest := func() int {
		t.Helper()

		resp, err := http.Get(
			server.URL + "/api/v1/lazy/ping",
		)
		if err != nil {
			t.Fatalf("Request failed: %v", err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Errorf("Failed to close response body: %v", err)
			}
		}()

		return resp.StatusCode
	}

	// Verify the initial route works.
	if status := sendRequest(); status != http.StatusOK {
		t.Fatalf("Initial route: expected 200, got %d", status)
	}

	if got := oldUpstream.GetRequestCount(); got != 1 {
		t.Fatalf("Expected old upstream to receive 1 request, got %d", got)
	}

	// Prepare new configuration:
	// different upstream + enabled rate limiting.
	updatedRoutes := []config.RouteConfig{
		initialRoutes[0],
	}

	updatedRoutes[0].Upstreams = []config.UpstreamConfig{
		{
			URL:    newUpstream.URL,
			Weight: 1,
		},
	}

	updatedRoutes[0].RateLimit = config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 1,
	}

	// Simulate the same application sequence used by main.go.
	applyRoutes := func(routes []config.RouteConfig) error {
		if config.HasEnabledRateLimit(routes) {
			if err := limiter.EnsureInitialized(); err != nil {
				return err
			}
		}

		return rt.LoadRoutes(routes)
	}

	// Redis connection must fail.
	err := applyRoutes(updatedRoutes)

	if err == nil {
		t.Fatal("Expected Redis initialization to fail")
	}

	t.Logf("Expected Redis initialization failure: %v", err)

	// The old routing table must remain functional.
	if status := sendRequest(); status != http.StatusOK {
		t.Fatalf(
			"Previous route should remain active: expected 200, got %d",
			status,
		)
	}

	// Old upstream must receive both requests.
	if got := oldUpstream.GetRequestCount(); got != 2 {
		t.Errorf(
			"Expected old upstream to receive 2 requests, got %d",
			got,
		)
	}

	// New upstream must not receive any requests.
	if got := newUpstream.GetRequestCount(); got != 0 {
		t.Errorf(
			"New upstream should not receive requests, got %d",
			got,
		)
	}
}
