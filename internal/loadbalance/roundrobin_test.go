package loadbalance

import (
	"errors"
	"sync"
	"testing"

	"janusgate/internal/upstream"
)

func TestRoundRobin_NextCyclesThroughServers(t *testing.T) {
	balancer := NewRoundRobin()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
	}

	expected := []*upstream.Server{
		servers[0],
		servers[1],
		servers[2],
		servers[0],
		servers[1],
		servers[2],
		servers[0],
	}

	for i, want := range expected {
		got, err := balancer.Next(servers)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if got != want {
			t.Errorf(
				"call %d: expected %s, got %s",
				i,
				want.URL,
				got.URL,
			)
		}
	}
}

func TestRoundRobin_NextReturnsErrorWhenNoServers(t *testing.T) {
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
			balancer := NewRoundRobin()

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

func TestRoundRobin_NextWithSingleServer(t *testing.T) {
	balancer := NewRoundRobin()

	server := &upstream.Server{
		URL: "http://server-1",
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

func TestRoundRobin_NextConcurrentDistribution(t *testing.T) {
	const (
		serverCount    = 4
		workerCount    = 16
		callsPerWorker = 250
	)

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
		{URL: "http://server-4"},
	}

	balancer := NewRoundRobin()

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

	expectedCount := totalCalls / serverCount

	for _, server := range servers {
		if got := counts[server]; got != expectedCount {
			t.Errorf(
				"server %s: expected %d requests, got %d",
				server.URL,
				expectedCount,
				got,
			)
		}
	}
}
