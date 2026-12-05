package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResponseRecorder_WriteWithoutWriteHeader(t *testing.T) {
	underlying := httptest.NewRecorder()
	recorder := getRecorder(underlying)

	body := []byte("hello world")

	n, err := recorder.Write(body)
	if err != nil {
		t.Fatalf("Write returned unexpected error: %v", err)
	}

	if n != len(body) {
		t.Errorf("expected %d bytes written, got %d", len(body), n)
	}

	if recorder.StatusCode != http.StatusOK {
		t.Errorf(
			"expected status 200, got %d",
			recorder.StatusCode,
		)
	}

	if recorder.BytesWritten != int64(len(body)) {
		t.Errorf(
			"expected BytesWritten %d, got %d",
			len(body),
			recorder.BytesWritten,
		)
	}

	if underlying.Body.String() != string(body) {
		t.Errorf(
			"expected body %q, got %q",
			string(body),
			underlying.Body.String(),
		)
	}
}

func TestResponseRecorder_Unwrap(t *testing.T) {
	underlying := httptest.NewRecorder()
	recorder := getRecorder(underlying)

	got := recorder.Unwrap()

	if got != underlying {
		t.Fatal("Unwrap did not return the original ResponseWriter")
	}
}

func TestResponseRecorder_WriteAfterExplicitStatus(t *testing.T) {
	underlying := httptest.NewRecorder()
	recorder := getRecorder(underlying)

	recorder.WriteHeader(http.StatusAccepted)

	body := []byte("accepted")

	_, err := recorder.Write(body)
	if err != nil {
		t.Fatalf("Write returned unexpected error: %v", err)
	}

	if recorder.StatusCode != http.StatusAccepted {
		t.Errorf(
			"expected status 202, got %d",
			recorder.StatusCode,
		)
	}

	if recorder.BytesWritten != int64(len(body)) {
		t.Errorf(
			"expected %d bytes, got %d",
			len(body),
			recorder.BytesWritten,
		)
	}
}
