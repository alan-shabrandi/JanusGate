package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecovery_PassesThroughNormalRequest(t *testing.T) {
	handler := Recovery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status 204, got %d",
			recorder.Code,
		)
	}
}

func TestRecovery_RecoversFromPanic(t *testing.T) {
	handler := Recovery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("unexpected test panic")
	}))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf(
			"expected status 500, got %d",
			recorder.Code,
		)
	}

	if contentType := recorder.Header().Get("Content-Type"); !strings.Contains(
		contentType,
		"application/json",
	) {
		t.Errorf(
			"expected JSON content type, got %q",
			contentType,
		)
	}

	expectedMessage := "An unexpected internal error occurred."

	if !strings.Contains(recorder.Body.String(), expectedMessage) {
		t.Errorf(
			"expected response body to contain %q, got %q",
			expectedMessage,
			recorder.Body.String(),
		)
	}
}

func TestRecovery_DoesNotWriteSecondResponseAfterPanic(t *testing.T) {
	underlying := httptest.NewRecorder()

	writer := &responseRecorder{
		ResponseWriter: underlying,
	}

	handler := Recovery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("response already written"))

		panic("panic after response")
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(writer, req)

	if underlying.Code != http.StatusAccepted {
		t.Fatalf(
			"expected status 202, got %d",
			underlying.Code,
		)
	}

	if underlying.Body.String() != "response already written" {
		t.Errorf(
			"unexpected response body: %q",
			underlying.Body.String(),
		)
	}
}

func TestRecovery_RepanicsOnErrAbortHandler(t *testing.T) {
	handler := Recovery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	var recovered any

	func() {
		defer func() {
			recovered = recover()
		}()

		handler.ServeHTTP(recorder, req)
	}()

	if recovered != http.ErrAbortHandler {
		t.Fatalf(
			"expected panic %v, got %v",
			http.ErrAbortHandler,
			recovered,
		)
	}
}
