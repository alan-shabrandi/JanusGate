package loadbalance

import (
	"errors"
	"sync"
	"testing"

	"janusgate/internal/upstream"
)

func TestWeightedRoundRobin_DistributesAccordingToWeights(t *testing.T) {
	balancer := NewWeightedRoundRobin()

	servers := []*upstream.Server{
		{URL: "http://server-1", Weight: 3},
		{URL: "http://server-2", Weight: 1},
	}

	const totalRequests = 400

	counts := make(map[*upstream.Server]int)

	for i := 0; i < totalRequests; i++ {
		server, err := balancer.Next(servers)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		counts[server]++
	}

	expected := map[*upstream.Server]int{
		servers[0]: 300,
		servers[1]: 100,
	}

	for server, want := range expected {
		if got := counts[server]; got != want {
			t.Errorf(
				"server %s: expected %d requests, got %d",
				server.URL,
				want,
				got,
			)
		}
	}
}

func TestWeightedRoundRobin_ReturnsErrorWhenNoServers(t *testing.T) {
	tests := []struct {
		name    string
		servers []*upstream.Server
	}{
		{
			name:    "nil servers",
			servers: nil,
		},
		{
			name:    "empty servers",
			servers: []*upstream.Server{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balancer := NewWeightedRoundRobin()

			got, err := balancer.Next(tt.servers)

			if got != nil {
				t.Errorf("expected nil server, got %v", got)
			}

			if !errors.Is(err, ErrNoAvailableServer) {
				t.Errorf(
					"expected ErrNoAvailableServer, got %v",
					err,
				)
			}
		})
	}
}

func TestWeightedRoundRobin_WithSingleServer(t *testing.T) {
	balancer := NewWeightedRoundRobin()

	server := &upstream.Server{
		URL:    "http://server-1",
		Weight: 5,
	}

	servers := []*upstream.Server{server}

	for i := 0; i < 10; i++ {
		got, err := balancer.Next(servers)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if got != server {
			t.Errorf("call %d: expected the only available server", i)
		}
	}
}

func TestWeightedRoundRobin_NormalizesNonPositiveWeights(t *testing.T) {
	balancer := NewWeightedRoundRobin()

	servers := []*upstream.Server{
		{URL: "http://server-1", Weight: 0},
		{URL: "http://server-2", Weight: -5},
	}

	const totalRequests = 200

	counts := make(map[*upstream.Server]int)

	for i := 0; i < totalRequests; i++ {
		server, err := balancer.Next(servers)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		counts[server]++
	}

	for _, server := range servers {
		if got := counts[server]; got != 100 {
			t.Errorf(
				"server %s: expected 100 requests, got %d",
				server.URL,
				got,
			)
		}
	}
}

func TestWeightedRoundRobin_HandlesChangingServerPool(t *testing.T) {
	balancer := NewWeightedRoundRobin()

	oldServers := []*upstream.Server{
		{URL: "http://old-server-1", Weight: 2},
		{URL: "http://old-server-2", Weight: 1},
	}

	// Initialize the balancer with the old server pool.
	for i := 0; i < 6; i++ {
		_, err := balancer.Next(oldServers)
		if err != nil {
			t.Fatalf("unexpected error with old pool: %v", err)
		}
	}

	newServers := []*upstream.Server{
		{URL: "http://new-server-1", Weight: 2},
		{URL: "http://new-server-2", Weight: 1},
	}

	const totalRequests = 300

	counts := make(map[*upstream.Server]int)

	for i := 0; i < totalRequests; i++ {
		server, err := balancer.Next(newServers)
		if err != nil {
			t.Fatalf("unexpected error with new pool: %v", err)
		}

		counts[server]++
	}

	expected := map[*upstream.Server]int{
		newServers[0]: 200,
		newServers[1]: 100,
	}

	for server, want := range expected {
		if got := counts[server]; got != want {
			t.Errorf(
				"server %s: expected %d requests, got %d",
				server.URL,
				want,
				got,
			)
		}
	}
}

func TestWeightedRoundRobin_ConcurrentDistribution(t *testing.T) {
	const (
		workerCount    = 16
		callsPerWorker = 250
	)

	servers := []*upstream.Server{
		{URL: "http://server-1", Weight: 3},
		{URL: "http://server-2", Weight: 1},
	}

	balancer := NewWeightedRoundRobin()

	totalCalls := workerCount * callsPerWorker

	results := make(chan *upstream.Server, totalCalls)

	var wg sync.WaitGroup

	for i := 0; i < workerCount; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for j := 0; j < callsPerWorker; j++ {
				server, err := balancer.Next(servers)

				if err != nil {
					t.Errorf("unexpected error: %v", err)
					return
				}

				results <- server
			}
		}()
	}

	wg.Wait()
	close(results)

	counts := make(map[*upstream.Server]int)

	for server := range results {
		counts[server]++
	}

	expected := map[*upstream.Server]int{
		servers[0]: 3000,
		servers[1]: 1000,
	}

	for server, want := range expected {
		if got := counts[server]; got != want {
			t.Errorf(
				"server %s: expected %d requests, got %d",
				server.URL,
				want,
				got,
			)
		}
	}
}
