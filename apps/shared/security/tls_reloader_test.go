package security

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeSelfSignedCert(t *testing.T, certPath, keyPath, cn string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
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
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
}

func dialPeerCN(t *testing.T, addr string) string {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls dial %s failed: %v", addr, err)
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatal("expected peer certificate")
	}
	return certs[0].Subject.CommonName
}

func TestCertReloaderZeroDowntimeRotationAndPreservesPreviousOnCorrupt(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")

	writeSelfSignedCert(t, certPath, keyPath, "grain-cert-v1")

	reloader, err := NewCertReloader(certPath, keyPath, 20*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("NewCertReloader failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reloader.Start(ctx)

	ln, err := tls.Listen("tcp", "127.0.0.1:0", reloader.TLSConfig())
	if err != nil {
		t.Fatalf("tls.Listen failed: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				if tc, ok := conn.(*tls.Conn); ok {
					_ = tc.Handshake()
				}
			}(c)
		}
	}()

	// 1. Initial handshake serves v1.
	if cn := dialPeerCN(t, ln.Addr().String()); cn != "grain-cert-v1" {
		t.Fatalf("expected grain-cert-v1, got %q", cn)
	}

	// 2. Corrupt file must fail ReloadOnce while keeping live v1 certificate intact.
	if err := os.WriteFile(certPath, []byte("not-a-valid-pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reloader.ReloadOnce(); err == nil {
		t.Fatal("expected error loading corrupted cert")
	}
	if cn := dialPeerCN(t, ln.Addr().String()); cn != "grain-cert-v1" {
		t.Fatalf("expected previous v1 cert preserved after corrupt file, got %q", cn)
	}

	// 3. Rotate to v2 -> background watcher swaps seamlessly without restarting listener!
	writeSelfSignedCert(t, certPath, keyPath, "grain-cert-v2")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if dialPeerCN(t, ln.Addr().String()) == "grain-cert-v2" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected TLS listener to serve grain-cert-v2 after rotation, still got %q", dialPeerCN(t, ln.Addr().String()))
}
