package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
