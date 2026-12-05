package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWriteError_ProducesValidJSON(t *testing.T) {
	recorder := httptest.NewRecorder()

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	writeError(
		recorder,
		req,
		http.StatusBadGateway,
		"Bad Gateway",
		"Failed to reach upstream server.",
	)

	if recorder.Code != http.StatusBadGateway {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusBadGateway,
			recorder.Code,
		)
	}

	var response ErrorResponse

	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("response is not valid JSON: %v", err)
	}
}

func TestWriteError_PreservesErrorFields(t *testing.T) {
	tests := []struct {
		name    string
		code    int
		errType string
		message string
		path    string
	}{
		{
			name:    "Bad Gateway",
			code:    http.StatusBadGateway,
			errType: "Bad Gateway",
			message: "Failed to reach upstream server.",
			path:    "/api/v1/users",
		},
		{
			name:    "Gateway Timeout",
			code:    http.StatusGatewayTimeout,
			errType: "Gateway Timeout",
			message: "Upstream service failed to respond.",
			path:    "/api/v1/payments",
		},
		{
			name:    "Service Unavailable",
			code:    http.StatusServiceUnavailable,
			errType: "Service Unavailable",
			message: "Upstream service is temporarily unavailable.",
			path:    "/api/v1/orders",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			req := httptest.NewRequest(
				http.MethodGet,
				tt.path,
				nil,
			)

			writeError(
				recorder,
				req,
				tt.code,
				tt.errType,
				tt.message,
			)

			var response ErrorResponse

			if err := json.Unmarshal(
				recorder.Body.Bytes(),
				&response,
			); err != nil {
				t.Fatalf("failed to decode response: %v", err)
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

			if response.Code != tt.code {
				t.Errorf(
					"expected code %d, got %d",
					tt.code,
					response.Code,
				)
			}
		})
	}
}

func TestWriteError_UsesUTCTimestamp(t *testing.T) {
	recorder := httptest.NewRecorder()

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	before := time.Now().UTC()

	writeError(
		recorder,
		req,
		http.StatusBadGateway,
		"Bad Gateway",
		"Upstream unavailable.",
	)

	after := time.Now().UTC()

	var response ErrorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if response.Timestamp.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}

	if response.Timestamp.Location() != time.UTC {
		t.Errorf(
			"expected UTC timezone, got %v",
			response.Timestamp.Location(),
		)
	}

	if response.Timestamp.Before(before) {
		t.Error("timestamp is earlier than expected")
	}

	if response.Timestamp.After(after) {
		t.Error("timestamp is later than expected")
	}
}

func TestWriteError_PreservesRequestPath(t *testing.T) {
	recorder := httptest.NewRecorder()

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/payments/123?status=pending",
		nil,
	)

	writeError(
		recorder,
		req,
		http.StatusBadGateway,
		"Bad Gateway",
		"Upstream unavailable.",
	)

	var response ErrorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	expectedPath := "/api/v1/payments/123"

	if response.Path != expectedPath {
		t.Errorf(
			"expected path %q, got %q",
			expectedPath,
			response.Path,
		)
	}
}
