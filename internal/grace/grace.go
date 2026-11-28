// Package grace runs one or more servers and shuts them down gracefully when
// the process receives a termination signal or when a server stops on its own.
package grace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// Server is anything that can be started and stopped gracefully, such as an
// HTTP server, a gRPC server, or a Kafka consumer.
type Server interface {
	// Name identifies the server in logs and errors.
	Name() string
	// Start blocks while the server runs. It returns nil when the server stops
	// because of Shutdown, and an error when it fails.
	Start() error
	// Shutdown stops the server from accepting new work and waits for in-flight
	// work to finish. It returns early with an error when ctx is done.
	Shutdown(ctx context.Context) error
}

// App owns a set of servers and their shared shutdown timeout.
type App struct {
	servers         []Server
	shutdownTimeout time.Duration
}

// New returns an App that runs the given servers.
func New(shutdownTimeout time.Duration, servers ...Server) *App {
	return &App{servers: servers, shutdownTimeout: shutdownTimeout}
}

// shutdownSignals returns the OS signals that trigger graceful shutdown.
func shutdownSignals() []os.Signal {
	return []os.Signal{
		syscall.SIGINT,  // Ctrl+C
		syscall.SIGTERM, // sent by Kubernetes when stopping a pod
	}
}

type startResult struct {
	name string
	err  error
}

// Run starts every server and blocks until a shutdown signal arrives or a
// server stops. It then shuts all servers down within the shutdown timeout.
// It returns the joined errors from failed starts and shutdowns, or nil.
func (a *App) Run() error {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, shutdownSignals()...)
	defer signal.Stop(sig)

	results := make(chan startResult, len(a.servers))
	for _, s := range a.servers {
		go func(s Server) {
			results <- startResult{name: s.Name(), err: s.Start()}
		}(s)
	}

	// pending counts Start calls that have not returned yet.
	pending := len(a.servers)
	var errs []error

	select {
	case <-sig:
		log.Println("shutdown signal received")
	case r := <-results:
		pending--
		if r.err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.name, r.err))
		}
		log.Printf("[%s] stopped on its own, shutting down the others", r.name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout)
	defer cancel()

	shutdownErrs := make([]error, len(a.servers))
	var wg sync.WaitGroup
	for i, s := range a.servers {
		wg.Add(1)
		go func(i int, s Server) {
			defer wg.Done()
			if err := s.Shutdown(ctx); err != nil {
				shutdownErrs[i] = fmt.Errorf("%s shutdown: %w", s.Name(), err)
			}
		}(i, s)
	}
	wg.Wait()
	errs = append(errs, shutdownErrs...)

	// Wait for the remaining Start calls to return, but not past the timeout.
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", r.name, r.err))
			}
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("%d server(s) did not stop: %w", pending, ctx.Err()))
			pending = 0
		}
	}

	return errors.Join(errs...)
}
