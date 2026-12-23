// Package authclient provides an HTTPS client for communicating with the Auth service.
package authclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"grain_game/apps/shared/identity"
)

var (
	ErrUnauthorized = errors.New("auth unauthorized")
	ErrForbidden    = errors.New("auth forbidden")
	ErrUnavailable  = errors.New("auth unavailable")
)

// APIError captures structured errors returned by Auth HTTP endpoints.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("auth error %d (%s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("auth error %d: %s", e.Status, e.Message)
}

func (e *APIError) Unwrap() error {
	switch e.Status {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return ErrUnavailable
	default:
		return nil
	}
}

// ConsumedTicket holds the verified account identity returned when Gate consumes a ticket.
type ConsumedTicket struct {
	AccountID identity.AccountID `json:"accountId"`
	SessionID identity.SessionID `json:"sessionId"`
	ConnGen   int64              `json:"connGen"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// LoginResult is returned on client login.
type LoginResult struct {
	AccountID    identity.AccountID `json:"accountId"`
	SessionID    identity.SessionID `json:"sessionId"`
	SessionToken string             `json:"sessionToken"`
	ExpiresAt    time.Time          `json:"expiresAt"`
}

// TicketResult is returned when requesting a one-time gate admission ticket.
// Auth returns only the single assigned transport and endpoint for this ticket.
type TicketResult struct {
	Ticket    string    `json:"ticket"`
	ServerID  string    `json:"serverId"`
	Transport string    `json:"transport"`
	Endpoint  string    `json:"endpoint,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ServerEntry describes public server metadata (never exposing raw Gate addresses).
type ServerEntry struct {
	ServerID   string   `json:"serverId"`
	Status     string   `json:"status"`
	Transports []string `json:"transports,omitempty"`
}

// SessionInfo describes a validated login session.
type SessionInfo struct {
	AccountID identity.AccountID `json:"accountId"`
	SessionID identity.SessionID `json:"sessionId"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// Client calls Auth over HTTPS without placing secrets in URLs.
type Client struct {
	baseURL       string
	internalToken string
	http          *http.Client
}

// Option customizes Client construction.
type Option func(*Client)

// WithInternalToken sets the shared secret used for Gate-to-Auth internal endpoints.
func WithInternalToken(token string) Option {
	return func(c *Client) { c.internalToken = token }
}

// WithHTTPClient injects a custom *http.Client (for example httptest.Server.Client()).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.http = hc
		}
	}
}

// WithCACertFile trusts an additional PEM CA certificate for Auth HTTPS connections.
func WithCACertFile(path string) (Option, error) {
	if path == "" {
		return func(*Client) {}, nil
	}
	pemBytes, err := os.ReadFile(path)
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
	return func(c *Client) {
		c.http = &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS12,
					RootCAs:    pool,
				},
			},
		}
	}, nil
}

// New constructs an Auth HTTPS client.
func New(baseURL string, opts ...Option) (*Client, error) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasPrefix(u, "https://") {
		return nil, errors.New("auth base URL must use https://")
	}
	c := &Client{
		baseURL: u,
		http: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

// ConsumeTicket atomically validates and consumes a one-time ticket bound to (serverID, transport).
func (c *Client) ConsumeTicket(ctx context.Context, ticket, serverID, transport string) (*ConsumedTicket, error) {
	var out ConsumedTicket
	err := c.doJSON(ctx, http.MethodPost, "/v1/internal/tickets/consume", map[string]string{
		"ticket":    ticket,
		"serverId":  serverID,
		"transport": transport,
	}, map[string]string{
		"X-Internal-Token": c.internalToken,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Register creates a new account.
func (c *Client) Register(ctx context.Context, username, password string) (identity.AccountID, error) {
	var out struct {
		AccountID identity.AccountID `json:"accountId"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/v1/accounts", map[string]string{
		"username": username,
		"password": password,
	}, nil, &out)
	return out.AccountID, err
}

// Login authenticates an account and returns a session token.
func (c *Client) Login(ctx context.Context, username, password string) (*LoginResult, error) {
	var out LoginResult
	err := c.doJSON(ctx, http.MethodPost, "/v1/login", map[string]string{
		"username": username,
		"password": password,
	}, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// IssueTicket requests a short-lived one-time admission ticket for (serverID, transport).
func (c *Client) IssueTicket(ctx context.Context, sessionToken, serverID, transport string) (*TicketResult, error) {
	var out TicketResult
	body := map[string]string{"serverId": serverID}
	if transport != "" {
		body["transport"] = transport
	}
	err := c.doJSON(ctx, http.MethodPost, "/v1/tickets", body, map[string]string{
		"Authorization": "Bearer " + sessionToken,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListServers returns the servers advertised by Auth.
func (c *Client) ListServers(ctx context.Context) ([]ServerEntry, error) {
	var out struct {
		Servers []ServerEntry `json:"servers"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/v1/servers", nil, nil, &out)
	return out.Servers, err
}

// ValidateSession verifies a bearer session token.
func (c *Client) ValidateSession(ctx context.Context, sessionToken string) (*SessionInfo, error) {
	var out SessionInfo
	err := c.doJSON(ctx, http.MethodGet, "/v1/session", nil, map[string]string{
		"Authorization": "Bearer " + sessionToken,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Logout revokes a bearer session token.
func (c *Client) Logout(ctx context.Context, sessionToken string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/logout", nil, map[string]string{
		"Authorization": "Bearer " + sessionToken,
	}, nil)
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, headers map[string]string, dst any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode}
		_ = json.Unmarshal(data, apiErr)
		if apiErr.Message == "" {
			apiErr.Message = http.StatusText(resp.StatusCode)
		}
		return apiErr
	}
	if dst != nil && len(data) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return err
		}
	}
	return nil
}
