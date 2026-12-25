package security

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultCertReloadInterval controls how often CertReloader checks TLS files for rotation.
	DefaultCertReloadInterval = 30 * time.Second
)

// CertReloader provides lock-free zero-downtime TLS certificate rotation via tls.Config.GetCertificate.
// It hashes both cert and key files (handling K8s Secret atomic symlink swaps even within the same second)
// and preserves the previous valid certificate whenever a reload encounters a transient or corrupt file.
type CertReloader struct {
	certFile string
	keyFile  string
	interval time.Duration
	logger   *slog.Logger

	cert     atomic.Pointer[tls.Certificate]
	lastHash [sha256.Size]byte
}

// NewCertReloader loads and validates the initial TLS key pair immediately (Fail-Fast at startup).
func NewCertReloader(certFile, keyFile string, interval time.Duration, logger *slog.Logger) (*CertReloader, error) {
	certFile = strings.TrimSpace(certFile)
	keyFile = strings.TrimSpace(keyFile)
	if certFile == "" || keyFile == "" {
		return nil, errors.New("security: certFile and keyFile are required")
	}
	if interval <= 0 {
		interval = DefaultCertReloadInterval
	}
	r := &CertReloader{
		certFile: certFile,
		keyFile:  keyFile,
		interval: interval,
		logger:   logger,
	}
	if _, err := r.ReloadOnce(); err != nil {
		return nil, err
	}
	return r, nil
}

// ReloadOnce reads certFile and keyFile, validates the X.509 pair when content changed,
// and atomically publishes the new certificate. Returns reloaded=true when swapped.
func (r *CertReloader) ReloadOnce() (reloaded bool, err error) {
	certPEM, err := os.ReadFile(r.certFile)
	if err != nil {
		return false, fmt.Errorf("read tls cert %q: %w", r.certFile, err)
	}
	keyPEM, err := os.ReadFile(r.keyFile)
	if err != nil {
		return false, fmt.Errorf("read tls key %q: %w", r.keyFile, err)
	}
	h := sha256.New()
	_, _ = h.Write(certPEM)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(keyPEM)
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))

	if r.cert.Load() != nil && sum == r.lastHash {
		return false, nil
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return false, fmt.Errorf("parse tls key pair (%q, %q): %w", r.certFile, r.keyFile, err)
	}
	r.cert.Store(&pair)
	r.lastHash = sum
	return true, nil
}

// Start runs periodic certificate rotation checks until ctx is canceled.
func (r *CertReloader) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reloaded, err := r.ReloadOnce()
				if err != nil {
					if r.logger != nil {
						r.logger.Error("tls certificate reload failed; preserving previous certificate", "certFile", r.certFile, "err", err)
					}
					continue
				}
				if reloaded && r.logger != nil {
					r.logger.Warn("tls certificate rotated seamlessly", "certFile", r.certFile)
				}
			}
		}
	}()
}

// GetCertificate implements tls.Config.GetCertificate with zero locks on the TLS handshake hot path.
func (r *CertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	c := r.cert.Load()
	if c == nil {
		return nil, errors.New("security: no active TLS certificate loaded")
	}
	return c, nil
}

// TLSConfig builds a hardened TLS 1.2+ configuration wired to GetCertificate for zero-downtime rotation.
func (r *CertReloader) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: r.GetCertificate,
	}
}

// StartServerTLS loads certFile/keyFile fail-fast, starts a background CertReloader loop,
// and returns a hardened TLS 1.2+ *tls.Config together with an idempotent stop callback.
func StartServerTLS(certFile, keyFile string, interval time.Duration, logger *slog.Logger) (*tls.Config, func(), error) {
	reloader, err := NewCertReloader(certFile, keyFile, interval, logger)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	reloader.Start(ctx)
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(cancel)
	}
	return reloader.TLSConfig(), stop, nil
}

// ClientTLSConfig builds a hardened TLS 1.2+ client configuration, optionally trusting
// an additional PEM CA certificate file on top of the system trust store.
func ClientTLSConfig(caCertFile string, insecureSkipVerify bool) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: insecureSkipVerify,
	}
	caCertFile = strings.TrimSpace(caCertFile)
	if caCertFile == "" {
		return cfg, nil
	}
	pemBytes, err := os.ReadFile(caCertFile)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("invalid CA certificate PEM")
	}
	cfg.RootCAs = pool
	return cfg, nil
}
