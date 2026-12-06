package health

import (
    "testing"
    "time"

    "janusgate/internal/upstream"
)

func TestCheckerRecoversRegistryMarkedDownByPassiveHealth(t *testing.T) {
    const targetURL = "http://127.0.0.1:8081"

    registry := upstream.NewRegistry()
    registry.RegisterServer("benchmark-users", targetURL, 1)

    checker := NewChecker(registry, time.Minute)

    // Simulate a transient failure detected by Passive Health Checking.
    registry.SetHealth(targetURL, false)

    if registry.IsHealthy(targetURL) {
        t.Fatal("expected upstream to be DOWN initially")
    }

    // First successful active health check must not recover the upstream yet.
    checker.updateState(targetURL, true, "200 OK")

    if registry.IsHealthy(targetURL) {
        t.Fatal("upstream recovered before reaching rise threshold")
    }

    // Second consecutive successful check must restore the upstream.
    checker.updateState(targetURL, true, "200 OK")

    if !registry.IsHealthy(targetURL) {
        t.Fatal("expected active health checker to recover upstream after two successful checks")
    }
}
