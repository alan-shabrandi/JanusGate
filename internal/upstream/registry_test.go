package upstream

import (
	"sync"
	"sync/atomic"
	"testing"
)

func newRegistryForTest() (*Registry, string) {
	const targetURL = "http://upstream.test"

	reg := NewRegistry()
	reg.RegisterServer("test-route", targetURL, 1)

	return reg, targetURL
}

func TestRecordPassiveResult_FailureThreshold(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	for i := 1; i <= 2; i++ {
		changed := reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)

		if changed {
			t.Fatalf("failure %d: unexpected health state change", i)
		}

		if !reg.IsHealthy(targetURL) {
			t.Fatalf("failure %d: upstream became unhealthy too early", i)
		}
	}

	changed := reg.RecordPassiveResult(
		targetURL,
		PassiveResultFailure,
		3,
	)

	if !changed {
		t.Fatal("expected third consecutive failure to change health state")
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("expected upstream to be unhealthy after third failure")
	}

	// Further failures must not produce another state transition.
	changed = reg.RecordPassiveResult(
		targetURL,
		PassiveResultFailure,
		3,
	)

	if changed {
		t.Fatal("unexpected second health state transition")
	}
}

func TestRecordPassiveResult_SuccessResetsFailureStreak(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)
	}

	changed := reg.RecordPassiveResult(
		targetURL,
		PassiveResultSuccess,
		3,
	)

	if changed {
		t.Fatal("passive success must not change the health state")
	}

	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)

		if !reg.IsHealthy(targetURL) {
			t.Fatalf(
				"upstream became unhealthy after only %d failures following success",
				i+1,
			)
		}
	}

	changed = reg.RecordPassiveResult(
		targetURL,
		PassiveResultFailure,
		3,
	)

	if !changed {
		t.Fatal("expected third failure after reset to mark upstream unhealthy")
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("expected upstream to be unhealthy")
	}
}

func TestRecordPassiveResult_NeutralPreservesFailureStreak(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)
	}

	changed := reg.RecordPassiveResult(
		targetURL,
		PassiveResultNeutral,
		3,
	)

	if changed {
		t.Fatal("neutral result must not change health state")
	}

	if !reg.IsHealthy(targetURL) {
		t.Fatal("neutral result unexpectedly changed health state")
	}

	changed = reg.RecordPassiveResult(
		targetURL,
		PassiveResultFailure,
		3,
	)

	if !changed {
		t.Fatal("neutral result must preserve the previous failure streak")
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("expected upstream to be unhealthy after third failure")
	}
}

func TestRecordPassiveResult_DoesNotRecoverUnhealthyServer(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	reg.SetHealth(targetURL, false)

	changed := reg.RecordPassiveResult(
		targetURL,
		PassiveResultSuccess,
		3,
	)

	if changed {
		t.Fatal("passive success must not recover an unhealthy upstream")
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("passive success unexpectedly recovered upstream")
	}
}

func TestRecordPassiveResult_UnknownServer(t *testing.T) {
	reg := NewRegistry()

	changed := reg.RecordPassiveResult(
		"http://unknown.test",
		PassiveResultFailure,
		3,
	)

	if changed {
		t.Fatal("unknown server must not produce a state transition")
	}
}

func TestRecordPassiveResult_InvalidThreshold(t *testing.T) {
	tests := []struct {
		name      string
		threshold int
	}{
		{name: "zero threshold", threshold: 0},
		{name: "negative threshold", threshold: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg, targetURL := newRegistryForTest()

			changed := reg.RecordPassiveResult(
				targetURL,
				PassiveResultFailure,
				tt.threshold,
			)

			if !changed {
				t.Fatal("expected a single failure to trigger the normalized threshold")
			}

			if reg.IsHealthy(targetURL) {
				t.Fatal("expected upstream to be unhealthy")
			}
		})
	}
}

func TestSetHealth_ResetsPassiveFailureStreak(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)
	}

	reg.SetHealth(targetURL, false)
	reg.SetHealth(targetURL, true)

	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)

		if !reg.IsHealthy(targetURL) {
			t.Fatalf(
				"upstream became unhealthy after %d failures following SetHealth reset",
				i+1,
			)
		}
	}

	changed := reg.RecordPassiveResult(
		targetURL,
		PassiveResultFailure,
		3,
	)

	if !changed {
		t.Fatal("expected third failure after SetHealth reset to mark upstream unhealthy")
	}
}

func TestRecordPassiveResult_ConcurrentFailures(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	const (
		workers   = 100
		threshold = 25
	)

	var wg sync.WaitGroup
	var transitions atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			changed := reg.RecordPassiveResult(
				targetURL,
				PassiveResultFailure,
				threshold,
			)

			if changed {
				transitions.Add(1)
			}
		}()
	}

	wg.Wait()

	if !reg.IsHealthy(targetURL) {
		// Expected final state.
	} else {
		t.Fatal("expected upstream to become unhealthy after concurrent failures")
	}

	if got := transitions.Load(); got != 1 {
		t.Fatalf(
			"expected exactly one health state transition, got %d",
			got,
		)
	}
}

func TestRecordActiveResult_RejectsStaleHealthCheck(t *testing.T) {
	reg, targetURL := newRegistryForTest()

	// Capture the generation when the active check starts.
	oldGeneration, exists := reg.GetHealthGeneration(targetURL)
	if !exists {
		t.Fatal("expected registered upstream")
	}

	// Passive health marks the upstream DOWN.
	for i := 0; i < 3; i++ {
		reg.RecordPassiveResult(
			targetURL,
			PassiveResultFailure,
			3,
		)
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("expected upstream to be DOWN")
	}

	// A successful result from the old active check must be rejected.
	transition, accepted := reg.RecordActiveResult(
		targetURL,
		oldGeneration,
		true,
		3,
		2,
	)

	if accepted {
		t.Fatal("expected stale active health result to be rejected")
	}

	if transition != HealthTransitionNone {
		t.Fatalf(
			"expected no transition, got %v",
			transition,
		)
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("stale active result unexpectedly recovered upstream")
	}

	// A new active check uses the current generation.
	currentGeneration, exists := reg.GetHealthGeneration(targetURL)
	if !exists {
		t.Fatal("expected registered upstream")
	}

	// First new success must not recover the upstream.
	transition, accepted = reg.RecordActiveResult(
		targetURL,
		currentGeneration,
		true,
		3,
		2,
	)

	if !accepted || transition != HealthTransitionNone {
		t.Fatal("expected first current health check to be accepted without recovery")
	}

	if reg.IsHealthy(targetURL) {
		t.Fatal("upstream recovered after only one successful check")
	}

	// Second new success must recover the upstream.
	transition, accepted = reg.RecordActiveResult(
		targetURL,
		currentGeneration,
		true,
		3,
		2,
	)

	if !accepted {
		t.Fatal("expected second current health check to be accepted")
	}

	if transition != HealthTransitionUp {
		t.Fatalf(
			"expected HealthTransitionUp, got %v",
			transition,
		)
	}

	if !reg.IsHealthy(targetURL) {
		t.Fatal("expected upstream to recover after two current successful checks")
	}
}

func TestReplaceRoutes_RemovesOrphanedUpstreams(t *testing.T) {
	reg, oldURL := newRegistryForTest()

	const newURL = "http://new-upstream.test"

	reg.ReplaceRoutes([]RouteRegistration{
		{
			RouteID: "test-route",
			Upstreams: []ServerRegistration{
				{
					URL:    newURL,
					Weight: 2,
				},
			},
		},
	})

	servers := reg.GetServers("test-route")

	if len(servers) != 1 {
		t.Fatalf("expected one upstream, got %d", len(servers))
	}

	if servers[0].URL != newURL {
		t.Fatalf("expected %s, got %s", newURL, servers[0].URL)
	}

	statuses := reg.GetAllStatuses()

	if _, exists := statuses[oldURL]; exists {
		t.Error("removed upstream must not remain in the registry")
	}

	if _, exists := statuses[newURL]; !exists {
		t.Error("new upstream was not registered")
	}
}

func TestReplaceRoutes_PreservesSharedUpstreamState(t *testing.T) {
	reg := NewRegistry()

	const (
		sharedURL  = "http://shared-upstream.test"
		removedURL = "http://removed-upstream.test"
	)

	reg.RegisterServer("route-a", sharedURL, 1)
	reg.RegisterServer("route-b", sharedURL, 1)
	reg.RegisterServer("route-b", removedURL, 1)

	// Create two consecutive passive failures before reload.
	for i := 0; i < 2; i++ {
		reg.RecordPassiveResult(
			sharedURL,
			PassiveResultFailure,
			3,
		)
	}

	generationBefore, exists := reg.GetHealthGeneration(sharedURL)
	if !exists {
		t.Fatal("expected shared upstream to exist")
	}

	// Route A is removed, route B retains the shared upstream.
	reg.ReplaceRoutes([]RouteRegistration{
		{
			RouteID: "route-b",
			Upstreams: []ServerRegistration{
				{
					URL:    sharedURL,
					Weight: 1,
				},
			},
		},
	})

	// Shared upstream must remain registered and associated with route B.
	servers := reg.GetServers("route-b")

	if len(servers) != 1 {
		t.Fatalf("expected one upstream in route-b, got %d", len(servers))
	}

	if servers[0].URL != sharedURL {
		t.Fatalf("expected shared upstream, got %s", servers[0].URL)
	}

	// Its existing health generation must be preserved.
	generationAfter, exists := reg.GetHealthGeneration(sharedURL)
	if !exists {
		t.Fatal("shared upstream was unexpectedly removed")
	}

	if generationAfter != generationBefore {
		t.Fatalf(
			"expected generation %d to be preserved, got %d",
			generationBefore,
			generationAfter,
		)
	}

	// The two previous failures must also survive reload.
	// The third failure must mark the shared upstream DOWN.
	changed := reg.RecordPassiveResult(
		sharedURL,
		PassiveResultFailure,
		3,
	)

	if !changed {
		t.Fatal("expected preserved passive failure streak to trigger DOWN")
	}

	if reg.IsHealthy(sharedURL) {
		t.Fatal("expected shared upstream to become unhealthy")
	}

	// The removed upstream must no longer exist.
	statuses := reg.GetAllStatuses()

	if _, exists := statuses[removedURL]; exists {
		t.Error("unreferenced upstream must be removed")
	}
}
