package auth

import (
	"context"
	"reflect"
	"testing"
)

func TestGetUsername(t *testing.T) {
	t.Run("returns username from context", func(t *testing.T) {
		ctx := InjectClaims(context.Background(), Claims{
			Username: "test-user",
		})

		got, ok := GetUsername(ctx)

		if !ok {
			t.Fatal("expected username to exist")
		}

		if got != "test-user" {
			t.Errorf("expected test-user, got %q", got)
		}
	})

	t.Run("returns false when claims are missing", func(t *testing.T) {
		got, ok := GetUsername(context.Background())

		if ok {
			t.Fatal("expected username lookup to fail")
		}

		if got != "" {
			t.Errorf("expected empty username, got %q", got)
		}
	})
}

func TestGetUserRoles(t *testing.T) {
	t.Run("returns user roles", func(t *testing.T) {
		originalRoles := []string{"admin", "reader"}

		ctx := InjectClaims(context.Background(), Claims{
			Roles: originalRoles,
		})

		got, ok := GetUserRoles(ctx)

		if !ok {
			t.Fatal("expected roles to exist")
		}

		if !reflect.DeepEqual(got, originalRoles) {
			t.Fatalf("expected roles %v, got %v", originalRoles, got)
		}

		// Verify that returned roles are a defensive copy.
		got[0] = "modified"

		if originalRoles[0] != "admin" {
			t.Error("modifying returned roles must not modify original claims")
		}
	})

	t.Run("returns empty roles when claims have no roles", func(t *testing.T) {
		ctx := InjectClaims(context.Background(), Claims{})

		got, ok := GetUserRoles(ctx)

		if !ok {
			t.Fatal("expected claims to exist")
		}

		if len(got) != 0 {
			t.Errorf("expected empty roles, got %v", got)
		}
	})

	t.Run("returns false when claims are missing", func(t *testing.T) {
		got, ok := GetUserRoles(context.Background())

		if ok {
			t.Fatal("expected roles lookup to fail")
		}

		if got != nil {
			t.Errorf("expected nil roles, got %v", got)
		}
	})
}

func TestHasRole(t *testing.T) {
	tests := []struct {
		name      string
		claims    Claims
		hasClaims bool
		role      string
		expected  bool
	}{
		{
			name:      "exact role match",
			claims:    Claims{Roles: []string{"admin", "reader"}},
			hasClaims: true,
			role:      "admin",
			expected:  true,
		},
		{
			name:      "case insensitive role match",
			claims:    Claims{Roles: []string{"Admin"}},
			hasClaims: true,
			role:      "admin",
			expected:  true,
		},
		{
			name:      "role does not exist",
			claims:    Claims{Roles: []string{"reader"}},
			hasClaims: true,
			role:      "admin",
			expected:  false,
		},
		{
			name:      "empty roles",
			claims:    Claims{},
			hasClaims: true,
			role:      "admin",
			expected:  false,
		},
		{
			name:      "claims are missing",
			hasClaims: false,
			role:      "admin",
			expected:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()

			if tt.hasClaims {
				ctx = InjectClaims(ctx, tt.claims)
			}

			got := HasRole(ctx, tt.role)

			if got != tt.expected {
				t.Errorf(
					"expected HasRole to return %v, got %v",
					tt.expected,
					got,
				)
			}
		})
	}
}

func TestGetUserID(t *testing.T) {
	t.Run("returns user ID from context", func(t *testing.T) {
		ctx := InjectClaims(context.Background(), Claims{
			UserID: "user-123",
		})

		got, ok := GetUserID(ctx)

		if !ok {
			t.Fatal("expected user ID to exist")
		}

		if got != "user-123" {
			t.Errorf("expected user-123, got %q", got)
		}
	})

	t.Run("returns false when claims are missing", func(t *testing.T) {
		got, ok := GetUserID(context.Background())

		if ok {
			t.Fatal("expected user ID lookup to fail")
		}

		if got != "" {
			t.Errorf("expected empty user ID, got %q", got)
		}
	})
}
