package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type failingJSONResponseWriter struct {
	header     http.Header
	statusCode int
}

func newFailingJSONResponseWriter() *failingJSONResponseWriter {
	return &failingJSONResponseWriter{
		header: make(http.Header),
	}
}

func (w *failingJSONResponseWriter) Header() http.Header {
	return w.header
}

func (w *failingJSONResponseWriter) WriteHeader(statusCode int) {
	w.statusCode = statusCode
}

func (w *failingJSONResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("simulated response write failure")
}

func TestWriteJSONError_HandlesEncodingFailure(t *testing.T) {
	writer := newFailingJSONResponseWriter()

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/protected",
		nil,
	)

	writeJSONError(
		writer,
		req,
		"Authentication failed",
		http.StatusInternalServerError,
	)

	if writer.statusCode != http.StatusInternalServerError {
		t.Errorf(
			"expected status 500, got %d",
			writer.statusCode,
		)
	}

	if got := writer.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf(
			"expected Content-Type application/json, got %q",
			got,
		)
	}
}
