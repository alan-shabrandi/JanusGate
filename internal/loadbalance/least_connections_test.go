package loadbalance

import (
	"errors"
	"sync"
	"testing"

	"janusgate/internal/upstream"
)

func TestLeastConnections_SelectsServerWithFewestConnections(t *testing.T) {
	balancer := NewLeastConnections()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
		{URL: "http://server-3"},
	}

	servers[0].ActiveConns.Store(10)
	servers[1].ActiveConns.Store(3)
	servers[2].ActiveConns.Store(7)

	got, err := balancer.Next(servers)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got != servers[1] {
		t.Errorf(
			"expected server-2 with 3 connections, got %s",
			got.URL,
		)
	}
}

func TestLeastConnections_UpdatesConnectionCounts(t *testing.T) {
	balancer := NewLeastConnections()

	server1 := &upstream.Server{URL: "http://server-1"}
	server2 := &upstream.Server{URL: "http://server-2"}

	server1.ActiveConns.Store(1)
	server2.ActiveConns.Store(2)

	servers := []*upstream.Server{server1, server2}

	// Initially server-1 has fewer connections.
	got, err := balancer.Next(servers)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got != server1 {
		t.Errorf("expected server-1, got %s", got.URL)
	}

	// Simulate a change in active connection counts.
	server1.ActiveConns.Store(3)
	server2.ActiveConns.Store(2)

	got, err = balancer.Next(servers)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got != server2 {
		t.Errorf("expected server-2 after connection count update, got %s", got.URL)
	}
}

func TestLeastConnections_RotatesAmongTiedServers(t *testing.T) {
	balancer := NewLeastConnections()

	servers := []*upstream.Server{
		{URL: "http://server-1"},
		{URL: "http://server-2"},
	}

	servers[0].ActiveConns.Store(5)
	servers[1].ActiveConns.Store(5)

	expected := []*upstream.Server{
		servers[0],
		servers[1],
		servers[0],
		servers[1],
		servers[0],
		servers[1],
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

func TestLeastConnections_ReturnsErrorWhenNoServers(t *testing.T) {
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
			balancer := NewLeastConnections()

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

func TestLeastConnections_WithSingleServer(t *testing.T) {
	balancer := NewLeastConnections()

	server := &upstream.Server{
		URL: "http://server-1",
	}

	server.ActiveConns.Store(100)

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

func TestLeastConnections_ConcurrentDistribution(t *testing.T) {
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

	balancer := NewLeastConnections()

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
