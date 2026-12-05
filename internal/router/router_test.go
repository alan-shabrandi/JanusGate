package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"janusgate/internal/config"
)

func newRouterTestRoute(
	id string,
	prefix string,
	matchType string,
	upstreamURL string,
	methods ...string,
) config.RouteConfig {
	return config.RouteConfig{
		ID:         id,
		PathPrefix: prefix,
		MatchType:  matchType,
		Methods:    methods,
		Timeout:    2 * time.Second,
		Upstreams: []config.UpstreamConfig{
			{
				URL:    upstreamURL,
				Weight: 1,
			},
		},
	}
}

func performRouterRequest(
	router Router,
	method string,
	path string,
) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	return recorder
}

func TestRouter_HealthEndpoints(t *testing.T) {
	router := NewRouter(nil, nil, nil, nil)

	tests := []struct {
		name string
		path string
	}{
		{
			name: "healthz endpoint",
			path: "/healthz",
		},
		{
			name: "health endpoint",
			path: "/health",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := performRouterRequest(
				router,
				http.MethodGet,
				tt.path,
			)

			if recorder.Code != http.StatusOK {
				t.Errorf(
					"expected status 200, got %d",
					recorder.Code,
				)
			}

			if recorder.Body.String() != "OK" {
				t.Errorf(
					"expected body OK, got %q",
					recorder.Body.String(),
				)
			}
		})
	}
}

func TestRouter_ReturnsNotFound(t *testing.T) {
	router := NewRouter(nil, nil, nil, nil)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/unknown",
	)

	if recorder.Code != http.StatusNotFound {
		t.Errorf(
			"expected status 404, got %d",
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

	if response.Error != "Not Found" {
		t.Errorf(
			"expected error Not Found, got %q",
			response.Error,
		)
	}

	if response.Path != "/api/v1/unknown" {
		t.Errorf(
			"expected path /api/v1/unknown, got %q",
			response.Path,
		)
	}

	if response.Code != http.StatusNotFound {
		t.Errorf(
			"expected code 404, got %d",
			response.Code,
		)
	}
}

func TestRouter_ReturnsMethodNotAllowed(t *testing.T) {
	route := newRouterTestRoute(
		"user-service",
		"/api/v1/users",
		"prefix",
		"http://127.0.0.1:8081",
		http.MethodGet,
	)

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodPost,
		"/api/v1/users",
	)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Errorf(
			"expected status 405, got %d",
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

	if response.Error != "Method Not Allowed" {
		t.Errorf(
			"expected Method Not Allowed, got %q",
			response.Error,
		)
	}

	expectedMessage := "HTTP method POST is not allowed for this route"

	if response.Message != expectedMessage {
		t.Errorf(
			"expected message %q, got %q",
			expectedMessage,
			response.Message,
		)
	}
}

func TestRouter_PrefixMatchingRespectsPathBoundary(t *testing.T) {
	route := newRouterTestRoute(
		"user-service",
		"/api/v1",
		"prefix",
		"http://127.0.0.1:8081",
	)

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		nil,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v10/users",
	)

	if recorder.Code != http.StatusNotFound {
		t.Errorf(
			"expected status 404, got %d",
			recorder.Code,
		)
	}
}

func TestRouter_UsesLongestMatchingPrefix(t *testing.T) {
	genericServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("generic-upstream"))
		}),
	)
	defer genericServer.Close()

	specificServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("specific-upstream"))
		}),
	)
	defer specificServer.Close()

	routes := []config.RouteConfig{
		newRouterTestRoute(
			"generic-route",
			"/api",
			"prefix",
			genericServer.URL,
		),
		newRouterTestRoute(
			"specific-route",
			"/api/v1",
			"prefix",
			specificServer.URL,
		),
	}

	router := NewRouter(routes, nil, nil, nil)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users",
	)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	expectedBody := "specific-upstream"

	if recorder.Body.String() != expectedBody {
		t.Errorf(
			"expected %q, got %q",
			expectedBody,
			recorder.Body.String(),
		)
	}
}

func TestRouter_PrefersExactMatchOverPrefix(t *testing.T) {
	prefixServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("prefix-upstream"))
		}),
	)
	defer prefixServer.Close()

	exactServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("exact-upstream"))
		}),
	)
	defer exactServer.Close()

	routes := []config.RouteConfig{
		newRouterTestRoute(
			"prefix-route",
			"/api",
			"prefix",
			prefixServer.URL,
		),
		newRouterTestRoute(
			"exact-route",
			"/api/v1/users",
			"exact",
			exactServer.URL,
		),
	}

	router := NewRouter(routes, nil, nil, nil)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/v1/users",
	)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	expectedBody := "exact-upstream"

	if recorder.Body.String() != expectedBody {
		t.Errorf(
			"expected %q, got %q",
			expectedBody,
			recorder.Body.String(),
		)
	}
}
