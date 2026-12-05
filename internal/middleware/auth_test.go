package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"janusgate/internal/auth"
)

type authTestValidator struct {
	claims    auth.Claims
	err       error
	calls     int
	lastToken string
}

func (v *authTestValidator) ValidateToken(
	ctx context.Context,
	tokenStr string,
) (auth.Claims, error) {
	v.calls++
	v.lastToken = tokenStr

	return v.claims, v.err
}

func assertAuthErrorResponse(
	t *testing.T,
	recorder *httptest.ResponseRecorder,
	expectedMessage string,
) {
	t.Helper()

	if recorder.Code != http.StatusUnauthorized {
		t.Errorf(
			"expected status 401, got %d",
			recorder.Code,
		)
	}

	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("expected application/json, got %q", got)
	}

	expectedChallenge := `Bearer realm="JanusGate"`

	if got := recorder.Header().Get("WWW-Authenticate"); got != expectedChallenge {
		t.Errorf(
			"expected WWW-Authenticate %q, got %q",
			expectedChallenge,
			got,
		)
	}

	var response errorResponse

	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}

	if response.Error != "Unauthorized" {
		t.Errorf("expected Unauthorized, got %q", response.Error)
	}

	if response.Message != expectedMessage {
		t.Errorf(
			"expected message %q, got %q",
			expectedMessage,
			response.Message,
		)
	}

	if response.Path != "/api/v1/users" {
		t.Errorf(
			"expected path /api/v1/users, got %q",
			response.Path,
		)
	}

	if response.Code != http.StatusUnauthorized {
		t.Errorf(
			"expected code 401, got %d",
			response.Code,
		)
	}

	if response.Timestamp.IsZero() {
		t.Error("expected non-zero timestamp")
	}
}

func TestAuthenticate_MissingAuthorizationHeader(t *testing.T) {
	validator := &authTestValidator{}
	nextCalled := false

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
	})

	handler := Authenticate(validator)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	assertAuthErrorResponse(
		t,
		recorder,
		"Authorization header is required",
	)

	if validator.calls != 0 {
		t.Errorf("expected no token validation, got %d calls", validator.calls)
	}

	if nextCalled {
		t.Error("next handler must not be called")
	}
}

func TestAuthenticate_InvalidAuthorizationFormat(t *testing.T) {
	tests := []struct {
		name   string
		header string
	}{
		{
			name:   "Basic authentication",
			header: "Basic some-token",
		},
		{
			name:   "missing bearer token separator",
			header: "Bearer",
		},
		{
			name:   "unsupported authentication scheme",
			header: "Token some-token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := &authTestValidator{}
			nextCalled := false

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalled = true
			})

			handler := Authenticate(validator)(next)

			req := httptest.NewRequest(
				http.MethodGet,
				"/api/v1/users",
				nil,
			)

			req.Header.Set(HeaderAuthorization, tt.header)

			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, req)

			assertAuthErrorResponse(
				t,
				recorder,
				"Authorization header format must be 'Bearer <token>'",
			)

			if validator.calls != 0 {
				t.Errorf(
					"expected no validation calls, got %d",
					validator.calls,
				)
			}

			if nextCalled {
				t.Error("next handler must not be called")
			}
		})
	}
}

func TestAuthenticate_EmptyBearerToken(t *testing.T) {
	validator := &authTestValidator{}
	nextCalled := false

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
	})

	handler := Authenticate(validator)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	req.Header.Set(HeaderAuthorization, "Bearer   ")

	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	assertAuthErrorResponse(
		t,
		recorder,
		"Token cannot be empty",
	)

	if validator.calls != 0 {
		t.Errorf("expected no validation calls, got %d", validator.calls)
	}

	if nextCalled {
		t.Error("next handler must not be called")
	}
}

func TestAuthenticate_InvalidToken(t *testing.T) {
	validator := &authTestValidator{
		err: auth.ErrInvalidToken,
	}

	nextCalled := false

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
	})

	handler := Authenticate(validator)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	req.Header.Set(HeaderAuthorization, "Bearer invalid-token")

	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	assertAuthErrorResponse(
		t,
		recorder,
		"Invalid or expired authentication token",
	)

	if validator.calls != 1 {
		t.Errorf("expected 1 validation call, got %d", validator.calls)
	}

	if validator.lastToken != "invalid-token" {
		t.Errorf(
			"expected token invalid-token, got %q",
			validator.lastToken,
		)
	}

	if nextCalled {
		t.Error("next handler must not be called")
	}
}

func TestAuthenticate_ValidToken(t *testing.T) {
	validator := &authTestValidator{
		claims: auth.Claims{
			UserID:   "user-123",
			Username: "test-user",
			Roles:    []string{"admin", "operator"},
		},
	}

	nextCalled := false

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true

		// Authorization must not reach the upstream handler.
		if got := r.Header.Get(HeaderAuthorization); got != "" {
			t.Errorf("Authorization header was not removed: %q", got)
		}

		// Identity headers must contain trusted JWT claims.
		if got := r.Header.Get(HeaderXUserID); got != "user-123" {
			t.Errorf("expected user ID user-123, got %q", got)
		}

		if got := r.Header.Get(HeaderXUserName); got != "test-user" {
			t.Errorf("expected username test-user, got %q", got)
		}

		if got := r.Header.Get(HeaderXUserRoles); got != "admin,operator" {
			t.Errorf("expected roles admin,operator, got %q", got)
		}

		// Claims must be available in request context.
		claims, ok := auth.GetUserClaims(r.Context())

		if !ok {
			t.Error("expected claims in request context")
		}

		if claims.UserID != "user-123" {
			t.Errorf("expected context user ID user-123, got %q", claims.UserID)
		}

		if claims.Username != "test-user" {
			t.Errorf("expected context username test-user, got %q", claims.Username)
		}

		if !auth.HasRole(r.Context(), "ADMIN") {
			t.Error("expected ADMIN role")
		}

		if !auth.HasRole(r.Context(), "operator") {
			t.Error("expected operator role")
		}

		if got, ok := auth.GetUserID(r.Context()); !ok || got != "user-123" {
			t.Errorf("unexpected GetUserID result: %q, %v", got, ok)
		}

		w.WriteHeader(http.StatusNoContent)
	})

	handler := Authenticate(validator)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	// Bearer scheme is case-insensitive and token whitespace is trimmed.
	req.Header.Set(HeaderAuthorization, "bEaReR   valid-token  ")

	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Errorf(
			"expected status 204, got %d",
			recorder.Code,
		)
	}

	if !nextCalled {
		t.Error("expected next handler to be called")
	}

	if validator.calls != 1 {
		t.Errorf("expected 1 validation call, got %d", validator.calls)
	}

	if validator.lastToken != "valid-token" {
		t.Errorf(
			"expected trimmed token valid-token, got %q",
			validator.lastToken,
		)
	}
}

func TestAuthenticate_RemovesSpoofedIdentityHeaders(t *testing.T) {
	validator := &authTestValidator{
		claims: auth.Claims{
			UserID:   "trusted-user",
			Username: "trusted-name",
			Roles:    []string{"user"},
		},
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(HeaderXUserID); got != "trusted-user" {
			t.Errorf("spoofed user ID was not replaced: %q", got)
		}

		if got := r.Header.Get(HeaderXUserName); got != "trusted-name" {
			t.Errorf("spoofed username was not replaced: %q", got)
		}

		if got := r.Header.Get(HeaderXUserRoles); got != "user" {
			t.Errorf("spoofed roles were not replaced: %q", got)
		}

		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	req.Header.Set(HeaderAuthorization, "Bearer valid-token")
	req.Header.Set(HeaderXUserID, "attacker-user")
	req.Header.Set(HeaderXUserName, "attacker-name")
	req.Header.Set(HeaderXUserRoles, "admin,superuser")

	recorder := httptest.NewRecorder()

	Authenticate(validator)(next).ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Errorf("expected status 204, got %d", recorder.Code)
	}
}

func TestAuthenticate_EmptyRolesRemoveSpoofedRoles(t *testing.T) {
	validator := &authTestValidator{
		claims: auth.Claims{
			UserID:   "user-123",
			Username: "test-user",
			Roles:    nil,
		},
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(HeaderXUserRoles); got != "" {
			t.Errorf("expected spoofed roles to be removed, got %q", got)
		}

		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/users",
		nil,
	)

	req.Header.Set(HeaderAuthorization, "Bearer valid-token")
	req.Header.Set(HeaderXUserRoles, "admin")

	recorder := httptest.NewRecorder()

	Authenticate(validator)(next).ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Errorf("expected status 204, got %d", recorder.Code)
	}
}

func TestAuthenticate_NilValidatorPanics(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered == nil {
			t.Error("expected panic when validator is nil")
		}
	}()

	_ = Authenticate(nil)
}

func TestAuthTestValidator_PropagatesValidationError(t *testing.T) {
	expectedErr := errors.New("validation service unavailable")

	validator := &authTestValidator{
		err: expectedErr,
	}

	_, err := validator.ValidateToken(
		context.Background(),
		"test-token",
	)

	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}
