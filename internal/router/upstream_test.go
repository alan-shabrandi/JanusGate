package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"janusgate/internal/config"
	"janusgate/internal/upstream"
)

func TestRouter_ReturnsUnavailableWhenNoHealthyUpstreams(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"user-service",
		"/api/v1/users",
		"prefix",
		server.URL,
	)

	registry := upstream.NewRegistry()
	registry.RegisterServer(route.ID, server.URL, 1)
	registry.SetHealth(server.URL, false)

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users",
	)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf(
			"expected status 503, got %d",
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

	expectedMessage := "No healthy upstream servers available for this route"

	if response.Message != expectedMessage {
		t.Errorf(
			"expected message %q, got %q",
			expectedMessage,
			response.Message,
		)
	}

	if upstreamCalls.Load() != 0 {
		t.Errorf(
			"expected no upstream calls, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_UsesUpstreamAfterHealthRecovery(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("recovered-upstream"))
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"user-service",
		"/api/v1/users",
		"prefix",
		server.URL,
	)

	registry := upstream.NewRegistry()
	registry.RegisterServer(route.ID, server.URL, 1)
	registry.SetHealth(server.URL, false)

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	// Initially, the upstream is unhealthy.
	firstResponse := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users",
	)

	if firstResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf(
			"expected initial status 503, got %d",
			firstResponse.Code,
		)
	}

	// Simulate successful health recovery.
	registry.SetHealth(server.URL, true)

	if !registry.IsHealthy(server.URL) {
		t.Fatal("expected upstream to be healthy")
	}

	// Requests should now reach the recovered upstream.
	secondResponse := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users",
	)

	if secondResponse.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200 after recovery, got %d",
			secondResponse.Code,
		)
	}

	expectedBody := "recovered-upstream"

	if got := strings.TrimSpace(secondResponse.Body.String()); got != expectedBody {
		t.Errorf(
			"expected body %q, got %q",
			expectedBody,
			got,
		)
	}
}

func TestRouter_StripsPrefixBeforeProxying(t *testing.T) {
	type requestSnapshot struct {
		Path     string
		RawQuery string
	}

	received := make(chan requestSnapshot, 1)

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received <- requestSnapshot{
				Path:     r.URL.Path,
				RawQuery: r.URL.RawQuery,
			}

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("prefix-stripped"))
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"user-service",
		"/api/v1",
		"prefix",
		server.URL+"/backend",
	)

	route.StripPrefix = true

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users/42?include=roles",
	)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	if got := strings.TrimSpace(recorder.Body.String()); got != "prefix-stripped" {
		t.Errorf(
			"expected body %q, got %q",
			"prefix-stripped",
			got,
		)
	}

	select {
	case snapshot := <-received:
		expectedPath := "/backend/users/42"

		if snapshot.Path != expectedPath {
			t.Errorf(
				"expected upstream path %q, got %q",
				expectedPath,
				snapshot.Path,
			)
		}

		expectedQuery := "include=roles"

		if snapshot.RawQuery != expectedQuery {
			t.Errorf(
				"expected query %q, got %q",
				expectedQuery,
				snapshot.RawQuery,
			)
		}

	default:
		t.Fatal("upstream did not receive the request")
	}
}

func TestRouter_UsesFirstUpstreamWhenRegistryIsNil(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			_, _ = w.Write([]byte("first-upstream"))
		}),
	)
	defer server.Close()

	router := &memoryRouter{}

	route := newRouterTestRoute(
		"no-registry-route",
		"/api",
		"prefix",
		server.URL,
	)

	if err := router.LoadRoutes([]config.RouteConfig{route}); err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	if router.registry != nil {
		t.Fatal("expected registry to be nil")
	}

	routes := router.routes.Load()
	if routes == nil {
		t.Fatal("expected routing table to be initialized")
	}

	if len(*routes) != 1 {
		t.Fatalf("expected 1 route, got %d", len(*routes))
	}

	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	recorder := httptest.NewRecorder()

	// Directly invoke the route handler to isolate its behavior.
	(*routes)[0].handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	if recorder.Body.String() != "first-upstream" {
		t.Errorf(
			"expected body %q, got %q",
			"first-upstream",
			recorder.Body.String(),
		)
	}

	if upstreamCalls.Load() != 1 {
		t.Errorf(
			"expected 1 upstream call, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_WithPositiveRetryAttempts(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("success"))
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"retry-route",
		"/api",
		"prefix",
		server.URL,
	)

	route.Retry.Attempts = 1

	registry := upstream.NewRegistry()

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	if recorder.Body.String() != "success" {
		t.Errorf(
			"expected body %q, got %q",
			"success",
			recorder.Body.String(),
		)
	}

	if upstreamCalls.Load() != 1 {
		t.Errorf(
			"expected 1 upstream call because first attempt succeeded, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_RetryStopsWhenNoUntriedHealthyUpstreamRemains(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream error"))
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"retry-exhausted-route",
		"/api",
		"prefix",
		server.URL,
	)

	route.Retry.Attempts = 1
	route.Retry.InitialInterval = time.Millisecond

	registry := upstream.NewRegistry()

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf(
			"expected status 502, got %d; body: %s",
			recorder.Code,
			recorder.Body.String(),
		)
	}

	var response ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	expectedMessage := "All retries to upstream servers failed"
	if response.Message != expectedMessage {
		t.Errorf(
			"expected message %q, got %q",
			expectedMessage,
			response.Message,
		)
	}

	if upstreamCalls.Load() == 0 {
		t.Error("expected at least one upstream call")
	}
}

func TestRouter_StopsRetryingAfterAllUpstreamsAreTried(t *testing.T) {
	var firstCalls atomic.Int32
	var secondCalls atomic.Int32

	firstServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			firstCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("first upstream failed"))
		}),
	)
	defer firstServer.Close()

	secondServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secondCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("second upstream failed"))
		}),
	)
	defer secondServer.Close()

	route := newRouterTestRoute(
		"retry-exhausted-route",
		"/api",
		"prefix",
		firstServer.URL,
	)

	route.Upstreams = append(route.Upstreams, config.UpstreamConfig{
		URL:    secondServer.URL,
		Weight: 1,
	})

	route.Retry.Attempts = 3
	route.Retry.InitialInterval = time.Millisecond

	registry := upstream.NewRegistry()

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf(
			"expected status 502, got %d; body: %s",
			recorder.Code,
			recorder.Body.String(),
		)
	}

	if firstCalls.Load() == 0 {
		t.Error("expected first upstream to receive a request")
	}

	if secondCalls.Load() == 0 {
		t.Error("expected second upstream to receive a request")
	}
}

func TestRouter_UsesKeyedBalancerForIPHash(t *testing.T) {
	var firstCalls atomic.Int32
	var secondCalls atomic.Int32

	firstServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			firstCalls.Add(1)
			_, _ = w.Write([]byte("first-upstream"))
		}),
	)
	defer firstServer.Close()

	secondServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secondCalls.Add(1)
			_, _ = w.Write([]byte("second-upstream"))
		}),
	)
	defer secondServer.Close()

	route := newRouterTestRoute(
		"ip-hash-route",
		"/api",
		"prefix",
		firstServer.URL,
	)

	route.Upstreams = append(route.Upstreams, config.UpstreamConfig{
		URL:    secondServer.URL,
		Weight: 1,
	})

	route.LBStrategy = "ip_hash"

	registry := upstream.NewRegistry()

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		registry,
		nil,
	)

	const clientIP = "198.51.100.10"

	makeRequest := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(
			http.MethodGet,
			"/api/users",
			nil,
		)
		req.Header.Set("X-Forwarded-For", clientIP)

		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)

		return recorder
	}

	firstResponse := makeRequest()

	if firstResponse.Code != http.StatusOK {
		t.Fatalf("first request: expected status 200, got %d", firstResponse.Code)
	}

	firstBody := firstResponse.Body.String()

	if firstBody != "first-upstream" && firstBody != "second-upstream" {
		t.Fatalf("unexpected first response body: %q", firstBody)
	}

	secondResponse := makeRequest()

	if secondResponse.Code != http.StatusOK {
		t.Fatalf("second request: expected status 200, got %d", secondResponse.Code)
	}

	if secondResponse.Body.String() != firstBody {
		t.Errorf(
			"same client IP should select the same upstream: first=%q second=%q",
			firstBody,
			secondResponse.Body.String(),
		)
	}

	totalCalls := firstCalls.Load() + secondCalls.Load()

	if totalCalls != 2 {
		t.Errorf("expected 2 total upstream calls, got %d", totalCalls)
	}
}

func TestRouter_ReturnsBadGatewayWhenSelectedUpstreamHasNoProxy(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("actual-upstream"))
		}),
	)
	defer server.Close()

	const routeID = "orphaned-upstream-route"
	const orphanURL = "http://127.0.0.1:1"

	registry := upstream.NewRegistry()

	router := &memoryRouter{
		registry: registry,
	}

	route := newRouterTestRoute(
		routeID,
		"/api",
		"prefix",
		server.URL,
	)

	route.LBStrategy = "round_robin"

	if err := router.LoadRoutes([]config.RouteConfig{route}); err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	// Replace the registry pool after route loading with an upstream that
	// has no corresponding proxy in the router's configured route.
	// This deliberately creates the inconsistent state that this test covers.
	registry.ReplaceRoutes([]upstream.RouteRegistration{
		{
			RouteID: routeID,
			Upstreams: []upstream.ServerRegistration{
				{
					URL:    orphanURL,
					Weight: 1,
				},
			},
		},
	})

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf(
			"expected status 502, got %d; body: %s",
			recorder.Code,
			recorder.Body.String(),
		)
	}

	var response ErrorResponse

	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	expectedMessage := "Selected upstream handler not found"

	if response.Message != expectedMessage {
		t.Errorf(
			"expected message %q, got %q",
			expectedMessage,
			response.Message,
		)
	}

	if upstreamCalls.Load() != 0 {
		t.Errorf(
			"expected actual upstream not to be called, got %d calls",
			upstreamCalls.Load(),
		)
	}
}
