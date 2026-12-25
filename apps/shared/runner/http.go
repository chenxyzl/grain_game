package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"grain_game/apps/shared/security"
)

const (
	defaultHTTPReadHeaderTimeout = 5 * time.Second
	defaultHTTPReadTimeout       = 15 * time.Second
	defaultHTTPWriteTimeout      = 15 * time.Second
	defaultHTTPIdleTimeout       = 60 * time.Second
	defaultHTTPShutdownTimeout   = 10 * time.Second
)

// HTTPServerOptions configures an HTTP or TLS-hot-reloaded HTTPS server managed by ServeHTTP.
type HTTPServerOptions struct {
	Name              string
	Addr              string
	Handler           http.Handler
	TLSCert           string
	TLSKey            string
	RequireTLS        bool
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	Logger            *slog.Logger
	StartFields       []any
	// OnListening is an optional callback invoked once the TCP listener is bound (useful for tests).
	OnListening func(addr string)
}

// ServeHTTP starts an HTTP/HTTPS server (with automatic CertReloader hot-rotation when TLS is configured),
// blocks until SIGINT/SIGTERM or fatal listener error, and performs a bounded graceful shutdown.
func ServeHTTP(opts HTTPServerOptions) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return ServeHTTPContext(ctx, opts)
}

// ServeHTTPContext runs ServeHTTP bound to ctx for deterministic cancellation in tests or embedded callers.
func ServeHTTPContext(ctx context.Context, opts HTTPServerOptions) error {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "http server"
	}
	if opts.Handler == nil {
		return fmt.Errorf("%s: handler is required", name)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	useTLS := strings.TrimSpace(opts.TLSCert) != "" && strings.TrimSpace(opts.TLSKey) != ""
	if opts.RequireTLS && !useTLS {
		return fmt.Errorf("%s: TLS certificate and key are required", name)
	}

	readHeaderTimeout := opts.ReadHeaderTimeout
	if readHeaderTimeout <= 0 {
		readHeaderTimeout = defaultHTTPReadHeaderTimeout
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = defaultHTTPReadTimeout
	}
	writeTimeout := opts.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultHTTPWriteTimeout
	}
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultHTTPIdleTimeout
	}
	shutTimeout := opts.ShutdownTimeout
	if shutTimeout <= 0 {
		shutTimeout = defaultHTTPShutdownTimeout
	}

	srv := &http.Server{
		Addr:              opts.Addr,
		Handler:           opts.Handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	if useTLS {
		tlsCfg, stopTLS, err := security.StartServerTLS(opts.TLSCert, opts.TLSKey, security.DefaultCertReloadInterval, logger)
		if err != nil {
			return err
		}
		defer stopTLS()
		srv.TLSConfig = tlsCfg
	}

	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return err
	}
	if opts.OnListening != nil {
		opts.OnListening(ln.Addr().String())
	}

	fields := make([]any, 0, 6+len(opts.StartFields))
	fields = append(fields, "addr", ln.Addr().String(), "tls", useTLS, "tlsHotReload", useTLS)
	fields = append(fields, opts.StartFields...)
	logger.Warn(name+" starting", fields...)

	errCh := make(chan error, 1)
	go func() {
		var serveErr error
		if useTLS {
			serveErr = srv.ServeTLS(ln, "", "")
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Warn(name + " shutting down")
	case err := <-errCh:
		if err != nil {
			logger.Error(name+" failed", "err", err)
			return err
		}
		return nil
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), shutTimeout)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.Error(name+" shutdown error", "err", err)
		return err
	}
	logger.Warn(name + " stopped successfully")
	return nil
}
