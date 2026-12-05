package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRequestID_PreservesValidIncomingID(t *testing.T) {
	tests := []struct {
		name string
		id   string
	}{
		{
			name: "normal ID",
			id:   "req-1234_abcd.efgh",
		},
		{
			name: "maximum length ID",
			id:   strings.Repeat("a", 64),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var contextID string

			handler := RequestID()(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					contextID = GetRequestID(r.Context())

					if got := r.Header.Get(HeaderXRequestID); got != tt.id {
						t.Errorf("expected request header %q, got %q", tt.id, got)
					}
				},
			))

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			req.Header.Set(HeaderXRequestID, tt.id)

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			if contextID != tt.id {
				t.Errorf("expected context ID %q, got %q", tt.id, contextID)
			}

			if got := recorder.Header().Get(HeaderXRequestID); got != tt.id {
				t.Errorf("expected response header %q, got %q", tt.id, got)
			}

			if got := req.Header.Get(HeaderXRequestID); got != tt.id {
				t.Errorf("expected original request header %q, got %q", tt.id, got)
			}
		})
	}
}

func TestRequestID_GeneratesNewIDForInvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{
			name:  "empty ID",
			value: "",
		},
		{
			name:  "ID longer than 64 characters",
			value: strings.Repeat("a", 65),
		},
		{
			name:  "control character",
			value: "invalid\nid",
		},
		{
			name:  "non ASCII character",
			value: "invalid-é",
		},
		{
			name:  "forbidden characters",
			value: `invalid<id>`,
		},
		{
			name:  "double quote",
			value: `invalid"id`,
		},
		{
			name:  "single quote",
			value: "invalid'id",
		},
		{
			name:  "backslash",
			value: `invalid\id`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var generatedID string

			handler := RequestID()(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					generatedID = GetRequestID(r.Context())
				},
			))

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			req.Header.Set(HeaderXRequestID, tt.value)

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)

			if generatedID == "" {
				t.Fatal("expected a generated request ID")
			}

			if generatedID == tt.value {
				t.Fatal("expected a new ID, but original ID was preserved")
			}

			if _, err := uuid.Parse(generatedID); err != nil {
				t.Errorf("expected a valid UUID, got %q: %v", generatedID, err)
			}

			if got := recorder.Header().Get(HeaderXRequestID); got != generatedID {
				t.Errorf(
					"expected response header %q, got %q",
					generatedID,
					got,
				)
			}

			if got := req.Header.Get(HeaderXRequestID); got != generatedID {
				t.Errorf(
					"expected request header %q, got %q",
					generatedID,
					got,
				)
			}
		})
	}
}

func TestGetRequestID(t *testing.T) {
	t.Run("returns request ID from context", func(t *testing.T) {
		expected := "request-123"

		ctx := context.WithValue(
			context.Background(),
			RequestIDKey,
			expected,
		)

		if got := GetRequestID(ctx); got != expected {
			t.Fatalf("expected %q, got %q", expected, got)
		}
	})

	t.Run("returns empty string when ID is missing", func(t *testing.T) {
		if got := GetRequestID(context.Background()); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})

	t.Run("returns empty string for non string value", func(t *testing.T) {
		ctx := context.WithValue(
			context.Background(),
			RequestIDKey,
			123,
		)

		if got := GetRequestID(ctx); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})
}

func TestIsValidRequestID(t *testing.T) {
	tests := []struct {
		name  string
		value string
		valid bool
	}{
		{
			name:  "normal ASCII ID",
			value: "request-123_ABC.xyz",
			valid: true,
		},
		{
			name:  "space is allowed",
			value: "request id",
			valid: true,
		},
		{
			name:  "control character",
			value: "request\nid",
			valid: false,
		},
		{
			name:  "DEL character",
			value: "request\x7fid",
			valid: false,
		},
		{
			name:  "unicode character",
			value: "request-é",
			valid: false,
		},
		{
			name:  "less than sign",
			value: "request<id",
			valid: false,
		},
		{
			name:  "greater than sign",
			value: "request>id",
			valid: false,
		},
		{
			name:  "double quote",
			value: `request"id`,
			valid: false,
		},
		{
			name:  "single quote",
			value: "request'id",
			valid: false,
		},
		{
			name:  "backslash",
			value: `request\id`,
			valid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isValidRequestID(tt.value)

			if got != tt.valid {
				t.Errorf(
					"expected validity %v for %q, got %v",
					tt.valid,
					tt.value,
					got,
				)
			}
		})
	}
}
