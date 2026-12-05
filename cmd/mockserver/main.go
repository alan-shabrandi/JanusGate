package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

type upstreamResponse struct {
	Message string `json:"message"`
	Port    string `json:"port"`
	Path    string `json:"path"`
}

func main() {
	ports := []string{"8081", "8082", "8083", "8084"}

	// First, reserve all ports before starting any server.
	listeners := make([]net.Listener, 0, len(ports))

	for _, port := range ports {
		listener, err := net.Listen("tcp", ":"+port)
		if err != nil {
			// Release previously reserved ports.
			for _, opened := range listeners {
				_ = opened.Close()
			}

			log.Fatalf(
				"Failed to bind mock upstream on port %s: %v",
				port,
				err,
			)
		}

		listeners = append(listeners, listener)
	}

	servers := make([]*http.Server, 0, len(ports))

	// Start all upstream servers.
	for i, listener := range listeners {
		port := ports[i]

		mux := http.NewServeMux()

		mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		})

		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")

			response := upstreamResponse{
				Message: "Response from upstream",
				Port:    port,
				Path:    r.URL.Path,
			}

			if err := json.NewEncoder(w).Encode(response); err != nil {
				log.Printf(
					"Failed to encode response from upstream %s: %v",
					port,
					err,
				)
			}
		})

		server := &http.Server{
			Addr:              ":" + port,
			Handler:           mux,
			ReadHeaderTimeout: 3 * time.Second,
		}

		servers = append(servers, server)

		go func(p string, ln net.Listener, srv *http.Server) {
			log.Printf("Starting mock upstream server on :%s", p)

			if err := srv.Serve(ln); err != nil &&
				!errors.Is(err, http.ErrServerClosed) {
				log.Printf(
					"Mock upstream server on :%s stopped unexpectedly: %v",
					p,
					err,
				)
			}
		}(port, listener, server)
	}

	log.Println("All mock upstream servers started successfully")

	// Wait for shutdown signal.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	<-sigChan

	log.Println("Shutting down mock upstream servers...")

	ctx, cancel := signal.NotifyContext(
		context.Background(),
	)
	defer cancel()

	_ = ctx

	shutdownCtx, shutdownCancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer shutdownCancel()

	for _, server := range servers {
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("Failed to shut down server: %v", err)
		}
	}

	log.Println("All mock upstream servers stopped")
}
