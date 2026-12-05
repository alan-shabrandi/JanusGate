package middleware

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestChain_AppliesMiddlewaresInCorrectOrder(t *testing.T) {
	var calls []string

	record := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, name+"-before")
				next.ServeHTTP(w, r)
				calls = append(calls, name+"-after")
			})
		}
	}

	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, "handler")
			w.WriteHeader(http.StatusOK)
		}),
		record("first"),
		record("second"),
	)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	expected := []string{
		"first-before",
		"second-before",
		"handler",
		"second-after",
		"first-after",
	}

	if !reflect.DeepEqual(calls, expected) {
		t.Errorf("expected execution order %v, got %v", expected, calls)
	}
}

func TestChain_NilHandlerReturnsNotFound(t *testing.T) {
	handler := Chain(nil)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d", recorder.Code)
	}
}

func TestChainBuilder_NewCopiesMiddlewareSlice(t *testing.T) {
	var calls []string

	first := Middleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, "first")
			next.ServeHTTP(w, r)
		})
	})

	second := Middleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, "second")
			next.ServeHTTP(w, r)
		})
	})

	original := []Middleware{first}
	builder := New(original...)

	// Changing the original slice must not affect the builder.
	original[0] = second

	handler := builder.ThenFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "handler")
	})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	expected := []string{"first", "handler"}

	if !reflect.DeepEqual(calls, expected) {
		t.Errorf("expected %v, got %v", expected, calls)
	}
}

func TestChainBuilder_UseReturnsIndependentBuilder(t *testing.T) {
	var calls []string

	makeMiddleware := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, name)
				next.ServeHTTP(w, r)
			})
		}
	}

	first := makeMiddleware("first")
	second := makeMiddleware("second")

	base := New(first)
	extended := base.Use(second)

	baseHandler := base.ThenFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "base-handler")
	})

	extendedHandler := extended.ThenFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, "extended-handler")
	})

	// Execute the original builder.
	baseHandler.ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/base", nil),
	)

	expectedBase := []string{"first", "base-handler"}

	if !reflect.DeepEqual(calls, expectedBase) {
		t.Errorf("expected base calls %v, got %v", expectedBase, calls)
	}

	// Reset calls before executing the extended builder.
	calls = nil

	extendedHandler.ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/extended", nil),
	)

	expectedExtended := []string{
		"first",
		"second",
		"extended-handler",
	}

	if !reflect.DeepEqual(calls, expectedExtended) {
		t.Errorf(
			"expected extended calls %v, got %v",
			expectedExtended,
			calls,
		)
	}
}
func TestChainBuilder_ThenNilHandlerReturnsNotFound(t *testing.T) {
	handler := New().Then(nil)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d", recorder.Code)
	}
}

func TestChainBuilder_ThenFuncNilReturnsNotFound(t *testing.T) {
	handler := New().ThenFunc(nil)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d", recorder.Code)
	}
}
