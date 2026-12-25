package runner

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"grain_game/apps/shared/security"
)

func writeTestCert(t *testing.T, certPath, keyPath string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "runner-http-test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestServeHTTPContextRequireTLSAndHTTPSLifecycle(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("pong"))
	})

	if err := ServeHTTPContext(context.Background(), HTTPServerOptions{
		Name:       "test-tls",
		Addr:       "127.0.0.1:0",
		Handler:    mux,
		RequireTLS: true,
	}); err == nil {
		t.Fatal("expected error when RequireTLS=true without cert/key")
	}

	dir := t.TempDir()
	certPath := filepath.Join(dir, "srv.crt")
	keyPath := filepath.Join(dir, "srv.key")
	writeTestCert(t, certPath, keyPath)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addrCh := make(chan string, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- ServeHTTPContext(ctx, HTTPServerOptions{
			Name:       "test-https",
			Addr:       "127.0.0.1:0",
			Handler:    mux,
			TLSCert:    certPath,
			TLSKey:     keyPath,
			RequireTLS: true,
			OnListening: func(addr string) {
				addrCh <- addr
			},
		})
	}()

	addr := <-addrCh
	tlsCfg, err := security.ClientTLSConfig(certPath, false)
	if err != nil {
		t.Fatalf("ClientTLSConfig failed: %v", err)
	}
	hc := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}
	resp, err := hc.Get("https://" + addr + "/ping")
	if err != nil {
		t.Fatalf("GET /ping failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "pong" {
		t.Fatalf("unexpected response status=%d body=%q", resp.StatusCode, string(body))
	}

	cancel()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("ServeHTTPContext shutdown failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ServeHTTPContext did not shut down in time")
	}
}
