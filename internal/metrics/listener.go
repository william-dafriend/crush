package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// MetricsPath is the endpoint the listener serves.
const MetricsPath = "/metrics"

// shutdownTimeout bounds a graceful listener shutdown.
const shutdownTimeout = 5 * time.Second

// Listener serves the Prometheus metrics endpoint over TCP. It is
// started explicitly and shut down explicitly; nothing else owns it.
type Listener struct {
	addr string

	ln net.Listener
	h  *http.Server
}

// New returns a [Listener] that serves [MetricsPath] from addr (a
// host:port TCP address) once [Listener.Start] runs.
func New(addr string) *Listener {
	mux := http.NewServeMux()
	mux.Handle("GET "+MetricsPath, promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}))
	return &Listener{
		addr: addr,
		h:    &http.Server{Handler: mux},
	}
}

// Addr returns the address the listener is bound to. When addr asked
// for port 0, this is the port the OS assigned. Before [Listener.Start]
// it is the configured address.
func (l *Listener) Addr() string {
	if l.ln == nil {
		return l.addr
	}
	return l.ln.Addr().String()
}

// Start binds addr and serves metrics until ctx is done, shutting the
// listener down gracefully at that point. It returns once the listener
// is accepting connections. A bind failure is returned so the caller
// can decide whether to continue without metrics; serving errors are
// logged, since the listener is best-effort.
func (l *Listener) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", l.addr)
	if err != nil {
		return fmt.Errorf("failed to listen for metrics on %s: %w", l.addr, err)
	}
	l.ln = ln

	go func() {
		if err := l.h.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Metrics listener failed", "error", err)
		}
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		if err := l.Shutdown(shutdownCtx); err != nil {
			slog.Error("Failed to shut down metrics listener", "error", err)
		}
	}()

	return nil
}

// Shutdown stops the listener gracefully, waiting for in-flight scrapes
// to finish. ctx bounds the wait. Calling it more than once is safe.
func (l *Listener) Shutdown(ctx context.Context) error {
	return l.h.Shutdown(ctx)
}
