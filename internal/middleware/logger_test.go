package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func captureLoggerOutput(t *testing.T, run func()) string {
	t.Helper()

	var output bytes.Buffer

	previousLogger := slog.Default()

	slog.SetDefault(
		slog.New(
			slog.NewTextHandler(&output, nil),
		),
	)

	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
	})

	run()

	return output.String()
}

func TestLogger_LogsRequestsAccordingToStatus(t *testing.T) {
	tests := []struct {
		name          string
		status        int
		expectedLevel string
		expectedMsg   string
	}{
		{
			name:          "successful request",
			status:        http.StatusOK,
			expectedLevel: "INFO",
			expectedMsg:   "HTTP Request Handled",
		},
		{
			name:          "client error",
			status:        http.StatusNotFound,
			expectedLevel: "WARN",
			expectedMsg:   "HTTP Request Client Error",
		},
		{
			name:          "server error",
			status:        http.StatusInternalServerError,
			expectedLevel: "ERROR",
			expectedMsg:   "HTTP Request Failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logOutput := captureLoggerOutput(t, func() {
				next := http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(tt.status)
						_, _ = w.Write([]byte("hello"))
					},
				)

				handler := Logger(next)

				req := httptest.NewRequest(
					http.MethodGet,
					"/logger",
					nil,
				)

				req.RemoteAddr = "203.0.113.10:4321"

				recorder := httptest.NewRecorder()

				handler.ServeHTTP(recorder, req)

				if recorder.Code != tt.status {
					t.Errorf(
						"expected status %d, got %d",
						tt.status,
						recorder.Code,
					)
				}

				if recorder.Body.String() != "hello" {
					t.Errorf(
						"expected body %q, got %q",
						"hello",
						recorder.Body.String(),
					)
				}
			})

			expectedFields := []string{
				"level=" + tt.expectedLevel,
				"msg=\"" + tt.expectedMsg + "\"",
				"method=GET",
				"path=/logger",
				"status=" + strconv.Itoa(tt.status),
				"bytes_written=5",
				"latency=",
				"latency_ms=",
			}

			for _, field := range expectedFields {
				if !strings.Contains(logOutput, field) {
					t.Errorf(
						"expected log output to contain %q, got:\n%s",
						field,
						logOutput,
					)
				}
			}
		})
	}
}

func TestLogger_DefaultsStatusToOK(t *testing.T) {
	logOutput := captureLoggerOutput(t, func() {
		next := http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				// Intentionally do not write a response.
			},
		)

		handler := Logger(next)

		req := httptest.NewRequest(
			http.MethodGet,
			"/health",
			nil,
		)

		recorder := httptest.NewRecorder()

		handler.ServeHTTP(recorder, req)
	})

	expectedFields := []string{
		"level=INFO",
		"msg=\"HTTP Request Handled\"",
		"method=GET",
		"path=/health",
		"status=200",
		"bytes_written=0",
	}

	for _, field := range expectedFields {
		if !strings.Contains(logOutput, field) {
			t.Errorf(
				"expected log output to contain %q, got:\n%s",
				field,
				logOutput,
			)
		}
	}
}
