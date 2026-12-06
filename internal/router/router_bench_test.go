package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"janusgate/internal/config"
)

type benchResponseWriter struct {
	header http.Header
}

func (w *benchResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *benchResponseWriter) Write(b []byte) (int, error) {
	return len(b), nil
}

func (w *benchResponseWriter) WriteHeader(statusCode int) {}

var benchmarkHandler = http.HandlerFunc(
	func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	},
)

// Directly builds the router's routing table without creating real proxies.
func newBenchmarkRouter(route config.RouteConfig) *memoryRouter {
	entries := []routeEntry{
		{
			config:  route,
			handler: benchmarkHandler,
		},
	}

	r := &memoryRouter{}
	r.routes.Store(&entries)

	return r
}

func BenchmarkRouter_ServeHTTP_ExactMatch(b *testing.B) {
	r := newBenchmarkRouter(config.RouteConfig{
		ID:         "exact-route",
		PathPrefix: "/api/v1/status",
		MatchType:  "exact",
		Methods:    []string{http.MethodGet},
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/status",
		nil,
	)

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		w := &benchResponseWriter{}
		r.ServeHTTP(w, req)
	}
}

func BenchmarkRouter_ServeHTTP_PrefixMatch(b *testing.B) {
	r := newBenchmarkRouter(config.RouteConfig{
		ID:         "prefix-route",
		PathPrefix: "/api/v1/users",
		MatchType:  "prefix",
		Methods: []string{
			http.MethodGet,
			http.MethodPost,
		},
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users/12345/profile",
		nil,
	)

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		w := &benchResponseWriter{}
		r.ServeHTTP(w, req)
	}
}

func BenchmarkRouter_ServeHTTP_NotFound(b *testing.B) {
	r := newBenchmarkRouter(config.RouteConfig{
		ID:         "exact-route",
		PathPrefix: "/api/v1/status",
		MatchType:  "exact",
		Methods:    []string{http.MethodGet},
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/not-found",
		nil,
	)

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		w := &benchResponseWriter{}
		r.ServeHTTP(w, req)
	}
}

func BenchmarkRouter_ServeHTTP_MethodNotAllowed(b *testing.B) {
	r := newBenchmarkRouter(config.RouteConfig{
		ID:         "exact-route",
		PathPrefix: "/api/v1/status",
		MatchType:  "exact",
		Methods:    []string{http.MethodPost},
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/status",
		nil,
	)

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		w := &benchResponseWriter{}
		r.ServeHTTP(w, req)
	}
}
