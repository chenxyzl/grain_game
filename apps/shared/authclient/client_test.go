package authclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientHTTPSAndErrorMapping(t *testing.T) {
	if _, err := New("http://127.0.0.1:8443"); err == nil {
		t.Fatal("expected plain http:// URL to be rejected")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/internal/tickets/consume", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Token") != "secret-int" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthorized","message":"bad token"}`))
			return
		}
		var req struct {
			Ticket    string `json:"ticket"`
			ServerID  string `json:"serverId"`
			Transport string `json:"transport"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Ticket {
		case "ok":
			if req.Transport != "tcp" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(ConsumedTicket{AccountID: 7, SessionID: "sess_7", ConnGen: 2, ExpiresAt: time.Now().Add(time.Hour)})
		case "wrong":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"ticket_wrong_server","message":"wrong server"}`))
		case "down":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"unavailable","message":"redis down"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"ticket_invalid","message":"invalid"}`))
		}
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()

	c, err := New(srv.URL, WithInternalToken("secret-int"), WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := c.ConsumeTicket(ctx, "ok", "s1", "tcp")
	if err != nil || got.AccountID != 7 || got.ConnGen != 2 {
		t.Fatalf("unexpected consume ok: %+v %v", got, err)
	}
	if _, err := c.ConsumeTicket(ctx, "ok", "s1", "ws"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for wrong transport, got %v", err)
	}
	if _, err := c.ConsumeTicket(ctx, "bad", "s1", "ws"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if _, err := c.ConsumeTicket(ctx, "wrong", "s1", "ws"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := c.ConsumeTicket(ctx, "down", "s1", "ws"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}

	// Closed Auth server maps to ErrUnavailable
	srv.Close()
	if _, err := c.ConsumeTicket(ctx, "ok", "s1", "tcp"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable when server closed, got %v", err)
	}
}
