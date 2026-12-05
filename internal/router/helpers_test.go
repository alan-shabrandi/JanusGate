package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGetClientIP(t *testing.T) {
	tests := []struct {
		name       string
		xff        string
		xreal      string
		remoteAddr string
		expected   string
	}{
		{
			name:       "X-Forwarded-For single IP",
			xff:        "203.0.113.10",
			remoteAddr: "192.0.2.1:1234",
			expected:   "203.0.113.10",
		},
		{
			name:       "X-Forwarded-For multiple IPs",
			xff:        "203.0.113.10, 198.51.100.20, 192.0.2.1",
			remoteAddr: "192.0.2.1:1234",
			expected:   "203.0.113.10",
		},
		{
			name:       "X-Forwarded-For with whitespace",
			xff:        " 203.0.113.10 , 198.51.100.20 ",
			remoteAddr: "192.0.2.1:1234",
			expected:   "203.0.113.10",
		},
		{
			name:       "fallback to X-Real-IP",
			xreal:      "198.51.100.20",
			remoteAddr: "192.0.2.1:1234",
			expected:   "198.51.100.20",
		},
		{
			name:       "fallback to RemoteAddr",
			remoteAddr: "192.0.2.1:1234",
			expected:   "192.0.2.1:1234",
		},
		{
			name:       "X-Forwarded-For has priority over X-Real-IP",
			xff:        "203.0.113.10",
			xreal:      "198.51.100.20",
			remoteAddr: "192.0.2.1:1234",
			expected:   "203.0.113.10",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(
				http.MethodGet,
				"http://example.com/users",
				nil,
			)

			req.RemoteAddr = tt.remoteAddr

			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}

			if tt.xreal != "" {
				req.Header.Set("X-Real-IP", tt.xreal)
			}

			got := getClientIP(req)

			if got != tt.expected {
				t.Errorf(
					"expected IP %q, got %q",
					tt.expected,
					got,
				)
			}
		})
	}
}

func TestIsMethodAllowed(t *testing.T) {
	tests := []struct {
		name    string
		methods []string
		request string
		want    bool
	}{
		{
			name:    "empty methods allows all",
			methods: nil,
			request: http.MethodPost,
			want:    true,
		},
		{
			name:    "GET is allowed",
			methods: []string{http.MethodGet, http.MethodPost},
			request: http.MethodGet,
			want:    true,
		},
		{
			name:    "POST is allowed",
			methods: []string{http.MethodGet, http.MethodPost},
			request: http.MethodPost,
			want:    true,
		},
		{
			name:    "case insensitive matching",
			methods: []string{"get"},
			request: http.MethodGet,
			want:    true,
		},
		{
			name:    "uppercase configured method",
			methods: []string{"GET"},
			request: "get",
			want:    true,
		},
		{
			name:    "method is not allowed",
			methods: []string{http.MethodGet},
			request: http.MethodDelete,
			want:    false,
		},
		{
			name:    "empty request method",
			methods: []string{http.MethodGet},
			request: "",
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isMethodAllowed(tt.methods, tt.request)

			if got != tt.want {
				t.Errorf(
					"isMethodAllowed(%v, %q) = %v, want %v",
					tt.methods,
					tt.request,
					got,
					tt.want,
				)
			}
		})
	}
}

func TestWriteJSONError(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		errType    string
		message    string
		path       string
	}{
		{
			name:       "Not Found",
			statusCode: http.StatusNotFound,
			errType:    "Not Found",
			message:    "No matching route found",
			path:       "/api/v1/users",
		},
		{
			name:       "Method Not Allowed",
			statusCode: http.StatusMethodNotAllowed,
			errType:    "Method Not Allowed",
			message:    "HTTP method POST is not allowed",
			path:       "/api/v1/payments",
		},
		{
			name:       "Service Unavailable",
			statusCode: http.StatusServiceUnavailable,
			errType:    "Service Unavailable",
			message:    "No healthy upstream servers available",
			path:       "/api/v1/orders",
		},
		{
			name:       "Bad Gateway",
			statusCode: http.StatusBadGateway,
			errType:    "Bad Gateway",
			message:    "All upstream retries failed",
			path:       "/api/v1/products",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			before := time.Now().UTC()

			writeJSONError(
				recorder,
				tt.statusCode,
				tt.errType,
				tt.message,
				tt.path,
			)

			after := time.Now().UTC()

			if recorder.Code != tt.statusCode {
				t.Errorf(
					"expected status %d, got %d",
					tt.statusCode,
					recorder.Code,
				)
			}

			expectedContentType := "application/json"

			if got := recorder.Header().Get("Content-Type"); got != expectedContentType {
				t.Errorf(
					"expected Content-Type %q, got %q",
					expectedContentType,
					got,
				)
			}

			var response ErrorResponse

			if err := json.Unmarshal(
				recorder.Body.Bytes(),
				&response,
			); err != nil {
				t.Fatalf("failed to decode JSON response: %v", err)
			}

			if response.Error != tt.errType {
				t.Errorf(
					"expected error %q, got %q",
					tt.errType,
					response.Error,
				)
			}

			if response.Message != tt.message {
				t.Errorf(
					"expected message %q, got %q",
					tt.message,
					response.Message,
				)
			}

			if response.Path != tt.path {
				t.Errorf(
					"expected path %q, got %q",
					tt.path,
					response.Path,
				)
			}

			if response.Code != tt.statusCode {
				t.Errorf(
					"expected code %d, got %d",
					tt.statusCode,
					response.Code,
				)
			}

			if response.Timestamp.IsZero() {
				t.Fatal("expected non-zero timestamp")
			}

			if response.Timestamp.Location() != time.UTC {
				t.Errorf(
					"expected UTC timestamp, got %v",
					response.Timestamp.Location(),
				)
			}

			if response.Timestamp.Before(before) ||
				response.Timestamp.After(after) {
				t.Errorf(
					"timestamp %v is outside expected range",
					response.Timestamp,
				)
			}
		})
	}
}
