// Package server implements the mailcat HTTP API.
package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/hanleo-6/mailcat/internal/config"
	"github.com/hanleo-6/mailcat/internal/store"
)

// Notifier sends desktop notifications.
type Notifier interface {
	Notify(summary, body, path string)
}

// Converter queues HEIC files for conversion.
type Converter interface {
	Enqueue(filename string) bool
}

// Server serves the mailcat HTTP API.
type Server struct {
	cfg       *config.Config
	mux       *http.ServeMux
	logger    *log.Logger
	notifier  Notifier
	converter Converter
}

// New creates a Server with all HTTP routes registered.
func New(cfg *config.Config, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	s := &Server{
		cfg:    cfg,
		mux:    http.NewServeMux(),
		logger: logger,
	}

	auth := BearerAuth(cfg.Token)

	s.mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	s.mux.Handle("POST /upload", auth(http.HandlerFunc(s.handleUpload)))
	s.mux.Handle("GET /outbox", auth(http.HandlerFunc(s.handleOutboxGet)))
	s.mux.Handle("GET /outbox/{id}", auth(http.HandlerFunc(s.handleOutboxIDGet)))
	s.mux.Handle("POST /outbox/{id}/ack", auth(http.HandlerFunc(s.handleOutboxIDAck)))

	return s
}

// SetNotifier attaches a desktop notifier.
func (s *Server) SetNotifier(n Notifier) {
	s.notifier = n
}

// SetConverter attaches an HEIC conversion pool.
func (s *Server) SetConverter(c Converter) {
	s.converter = c
}

// Handler returns the server's HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Run binds all configured addresses and serves until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	if err := os.MkdirAll(s.cfg.InboxDir, 0o750); err != nil {
		return fmt.Errorf("create inbox_dir: %w", err)
	}
	if err := os.MkdirAll(s.cfg.OutboxDir, 0o750); err != nil {
		return fmt.Errorf("create outbox_dir: %w", err)
	}
	if removed, err := store.CleanPartials(s.cfg.InboxDir); err != nil {
		return fmt.Errorf("clean stale partials: %w", err)
	} else if removed > 0 {
		s.logger.Printf("removed %d stale partial file(s)", removed)
	}
	if pruned, err := store.OutboxPrune(s.cfg.OutboxDir, s.cfg.OutboxTTL.Duration); err != nil {
		s.logger.Printf("initial outbox prune failed: %v", err)
	} else if pruned > 0 {
		s.logger.Printf("pruned %d expired outbox item(s)", pruned)
	}

	listeners := make([]net.Listener, 0, len(s.cfg.Listen))
	for _, addr := range s.cfg.Listen {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			return fmt.Errorf("listen %s: %w", addr, err)
		}
		listeners = append(listeners, ln)
		s.logger.Printf("listening on %s", ln.Addr())
	}

	httpSrv := &http.Server{
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, len(listeners))
	var wg sync.WaitGroup

	if s.cfg.PruneInterval.Duration > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(s.cfg.PruneInterval.Duration)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					pruned, err := store.OutboxPrune(s.cfg.OutboxDir, s.cfg.OutboxTTL.Duration)
					if err != nil {
						s.logger.Printf("outbox prune failed: %v", err)
					} else if pruned > 0 {
						s.logger.Printf("pruned %d expired outbox item(s)", pruned)
					}
				}
			}
		}()
	}

	for _, ln := range listeners {
		wg.Add(1)
		go func(l net.Listener) {
			defer wg.Done()
			if err := httpSrv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("serve %s: %w", l.Addr(), err)
			}
		}(ln)
	}

	var runErr error
	select {
	case <-ctx.Done():
		s.logger.Printf("shutting down")
	case err := <-errCh:
		runErr = err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown: %w", err)
	}

	wg.Wait()
	return runErr
}
