package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStripPrefix(t *testing.T) {
	tests := []struct {
		name         string
		prefix       string
		initialPath  string
		expectedPath string
	}{
		{
			name:         "strip matching prefix",
			prefix:       "/api/v1",
			initialPath:  "/api/v1/users",
			expectedPath: "/users",
		},
		{
			name:         "path exactly matches prefix",
			prefix:       "/api/v1",
			initialPath:  "/api/v1",
			expectedPath: "/",
		},
		{
			name:         "empty prefix",
			prefix:       "",
			initialPath:  "/api/v1/users",
			expectedPath: "/api/v1/users",
		},
		{
			name:         "prefix does not match",
			prefix:       "/api",
			initialPath:  "/users",
			expectedPath: "/users",
		},
		{
			name:         "path without leading slash",
			prefix:       "api/v1",
			initialPath:  "api/v1/users",
			expectedPath: "/users",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var receivedPath string

			handler := http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					receivedPath = r.URL.Path
					w.WriteHeader(http.StatusOK)
				},
			)

			wrapped := StripPrefix(tt.prefix, handler)

			req := httptest.NewRequest(
				http.MethodGet,
				"http://example.com/",
				nil,
			)

			req.URL.Path = tt.initialPath

			recorder := httptest.NewRecorder()

			wrapped.ServeHTTP(recorder, req)

			if recorder.Code != http.StatusOK {
				t.Errorf(
					"expected status %d, got %d",
					http.StatusOK,
					recorder.Code,
				)
			}

			if receivedPath != tt.expectedPath {
				t.Errorf(
					"expected path %q, got %q",
					tt.expectedPath,
					receivedPath,
				)
			}
		})
	}
}

func TestStripPrefix_ClearsRawPath(t *testing.T) {
	var receivedPath string
	var receivedRawPath string

	handler := http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			receivedPath = r.URL.Path
			receivedRawPath = r.URL.RawPath
			w.WriteHeader(http.StatusOK)
		},
	)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/",
		nil,
	)

	req.URL.Path = "/api/v1/users/123"
	req.URL.RawPath = "/api/v1/users%2F123"

	recorder := httptest.NewRecorder()

	StripPrefix("/api/v1", handler).ServeHTTP(recorder, req)

	if receivedPath != "/users/123" {
		t.Errorf("expected path /users/123, got %q", receivedPath)
	}

	if receivedRawPath != "" {
		t.Errorf("expected empty RawPath, got %q", receivedRawPath)
	}
}

func TestStripPrefix_PreservesQueryParameters(t *testing.T) {
	var receivedQuery string

	handler := http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			receivedQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		},
	)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/api/v1/users?page=2&limit=10",
		nil,
	)

	recorder := httptest.NewRecorder()

	StripPrefix("/api/v1", handler).ServeHTTP(recorder, req)

	expectedQuery := "page=2&limit=10"

	if receivedQuery != expectedQuery {
		t.Errorf(
			"expected query %q, got %q",
			expectedQuery,
			receivedQuery,
		)
	}
}
