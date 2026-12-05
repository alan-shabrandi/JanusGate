package router

import (
	"testing"

	"janusgate/internal/config"
)

func TestRouter_RejectsProtectedRouteWithoutTokenManager(t *testing.T) {
	router := &memoryRouter{}

	// First, load a valid public route.
	publicRoute := newRouterTestRoute(
		"public-route",
		"/public",
		"prefix",
		"http://127.0.0.1:8081",
	)

	if err := router.LoadRoutes([]config.RouteConfig{publicRoute}); err != nil {
		t.Fatalf("failed to load public route: %v", err)
	}

	previousRoutes := router.routes.Load()

	if previousRoutes == nil {
		t.Fatal("expected initial routing table")
	}

	if len(*previousRoutes) != 1 {
		t.Fatalf(
			"expected 1 initial route, got %d",
			len(*previousRoutes),
		)
	}

	// Now attempt to load a protected route without TokenManager.
	protectedRoute := newRouterTestRoute(
		"private-route",
		"/private",
		"prefix",
		"http://127.0.0.1:8082",
	)

	protectedRoute.RequiresAuth = true

	err := router.LoadRoutes(
		[]config.RouteConfig{protectedRoute},
	)

	if err == nil {
		t.Fatal("expected error when loading protected route without TokenManager")
	}

	// A failed reload must preserve the previous routing table.
	currentRoutes := router.routes.Load()

	if currentRoutes != previousRoutes {
		t.Fatal("routing table changed after failed protected route load")
	}

	if len(*currentRoutes) != 1 {
		t.Fatalf(
			"expected previous routing table to contain 1 route, got %d",
			len(*currentRoutes),
		)
	}

	if (*currentRoutes)[0].config.ID != "public-route" {
		t.Errorf(
			"expected previous route public-route, got %q",
			(*currentRoutes)[0].config.ID,
		)
	}
}
