package auth

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testJWTSecret = "01234567890123456789012345678901"

func newTestJWTManager(t *testing.T) *JWTManager {
	t.Helper()

	manager, err := NewJWTManager(testJWTSecret, "test-issuer")
	if err != nil {
		t.Fatalf("failed to create JWT manager: %v", err)
	}

	return manager
}

func signTestToken(
	t *testing.T,
	method jwt.SigningMethod,
	key []byte,
	claims Claims,
) string {
	t.Helper()

	token := jwt.NewWithClaims(method, claims)

	signedToken, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("failed to sign test token: %v", err)
	}

	return signedToken
}

func validTestRegisteredClaims(issuer string) jwt.RegisteredClaims {
	now := time.Now().UTC()

	return jwt.RegisteredClaims{
		Issuer:    issuer,
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
	}
}

func TestNewJWTManager_RejectsShortSecret(t *testing.T) {
	manager, err := NewJWTManager("short-secret", "test-issuer")

	if err == nil {
		t.Fatal("expected error for secret shorter than 32 bytes")
	}

	if manager != nil {
		t.Fatal("expected nil manager for invalid secret")
	}

	expected := "secret key must be at least 32 bytes for HS256"

	if err.Error() != expected {
		t.Errorf("expected error %q, got %q", expected, err.Error())
	}
}

func TestNewJWTManager_DefaultsEmptyIssuer(t *testing.T) {
	manager, err := NewJWTManager(testJWTSecret, "")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if manager == nil {
		t.Fatal("expected manager, got nil")
	}

	if manager.issuer != "janusgate" {
		t.Errorf(
			"expected default issuer janusgate, got %q",
			manager.issuer,
		)
	}
}

func TestGenerateTokenAndValidateToken(t *testing.T) {
	manager := newTestJWTManager(t)

	userID := "user-123"
	username := "test-user"
	roles := []string{"admin", "reader"}

	token, err := manager.GenerateToken(
		context.Background(),
		userID,
		username,
		roles,
		time.Hour,
	)

	if err != nil {
		t.Fatalf("GenerateToken returned unexpected error: %v", err)
	}

	if token == "" {
		t.Fatal("expected generated JWT, got empty token")
	}

	claims, err := manager.ValidateToken(
		context.Background(),
		token,
	)

	if err != nil {
		t.Fatalf("ValidateToken returned unexpected error: %v", err)
	}

	if claims.UserID != userID {
		t.Errorf("expected UserID %q, got %q", userID, claims.UserID)
	}

	if claims.Username != username {
		t.Errorf("expected Username %q, got %q", username, claims.Username)
	}

	if !reflect.DeepEqual(claims.Roles, roles) {
		t.Errorf("expected roles %v, got %v", roles, claims.Roles)
	}

	if claims.Issuer != "test-issuer" {
		t.Errorf("expected issuer test-issuer, got %q", claims.Issuer)
	}

	if claims.ExpiresAt == nil {
		t.Fatal("expected expiration claim")
	}

	if !claims.ExpiresAt.After(time.Now()) {
		t.Error("expected token expiration to be in the future")
	}

	if claims.IssuedAt == nil {
		t.Error("expected issued-at claim")
	}

	if claims.NotBefore == nil {
		t.Error("expected not-before claim")
	}
}

func TestValidateToken_RejectsInvalidTokens(t *testing.T) {
	manager := newTestJWTManager(t)

	wrongKey := []byte("abcdefghijklmnopqrstuvwxyz123456")
	now := time.Now().UTC()

	wrongSignatureToken := signTestToken(
		t,
		jwt.SigningMethodHS256,
		wrongKey,
		Claims{
			RegisteredClaims: validTestRegisteredClaims("test-issuer"),
		},
	)

	unsupportedAlgorithmToken := signTestToken(
		t,
		jwt.SigningMethodHS384,
		[]byte(testJWTSecret),
		Claims{
			RegisteredClaims: validTestRegisteredClaims("test-issuer"),
		},
	)

	wrongIssuerToken := signTestToken(
		t,
		jwt.SigningMethodHS256,
		[]byte(testJWTSecret),
		Claims{
			RegisteredClaims: validTestRegisteredClaims("another-issuer"),
		},
	)

	expiredClaims := jwt.RegisteredClaims{
		Issuer:    "test-issuer",
		IssuedAt:  jwt.NewNumericDate(now.Add(-2 * time.Minute)),
		NotBefore: jwt.NewNumericDate(now.Add(-2 * time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(-time.Minute)),
	}

	expiredToken := signTestToken(
		t,
		jwt.SigningMethodHS256,
		[]byte(testJWTSecret),
		Claims{
			RegisteredClaims: expiredClaims,
		},
	)

	missingExpirationToken := signTestToken(
		t,
		jwt.SigningMethodHS256,
		[]byte(testJWTSecret),
		Claims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer: "test-issuer",
			},
		},
	)

	tests := []struct {
		name  string
		token string
	}{
		{
			name:  "malformed token",
			token: "not-a-valid-jwt",
		},
		{
			name:  "wrong signing key",
			token: wrongSignatureToken,
		},
		{
			name:  "unsupported signing algorithm",
			token: unsupportedAlgorithmToken,
		},
		{
			name:  "wrong issuer",
			token: wrongIssuerToken,
		},
		{
			name:  "expired token",
			token: expiredToken,
		},
		{
			name:  "missing expiration claim",
			token: missingExpirationToken,
		},
		{
			name:  "empty token",
			token: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := manager.ValidateToken(
				context.Background(),
				tt.token,
			)

			if err == nil {
				t.Fatal("expected token validation error")
			}

			if !errors.Is(err, ErrInvalidToken) {
				t.Errorf(
					"expected ErrInvalidToken, got %v",
					err,
				)
			}

			if claims.UserID != "" {
				t.Errorf(
					"expected empty claims after validation failure, got UserID %q",
					claims.UserID,
				)
			}
		})
	}
}
