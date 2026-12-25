package internal

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/security"
)

var (
	ErrServerMaintenance = errors.New("server is under maintenance")
	ErrInvalidServerState = errors.New("invalid server status")
)

// ServerStateOverride stores operator-controlled runtime status and maintenance notice for a serverId.
type ServerStateOverride struct {
	Status string `json:"status"` // "online" | "busy" | "maintenance"
	Notice string `json:"notice,omitempty"`
}

// AccountSummary is a sanitized admin view of an account (never exposes password hash or tokens).
type AccountSummary struct {
	AccountID    identity.AccountID `json:"accountId"`
	Username     string             `json:"username"`
	Banned       bool               `json:"banned"`
	BanReason    string             `json:"banReason,omitempty"`
	BanUntil     *time.Time         `json:"banUntil,omitempty"`
	TokenVersion int64              `json:"tokenVersion"`
	CreatedAt    time.Time          `json:"createdAt"`
}

// ServiceOptions configures Auth security, Gate directory discovery, and rate-limiting policies.
type ServiceOptions struct {
	SessionTTL        time.Duration
	TicketTTL         time.Duration
	LoginIPLimit      int
	LoginAccountLimit int
	RegisterIPLimit   int
	RateWindow        time.Duration
	Argon2            security.Argon2Params
	Tickets           TicketStore
	Directory         GateDirectory // Gate discovery source (etcd or static)
	Queue             LoginQueue    // Optional FIFO login queue when QueueMaxOnline > 0
	QueueMaxOnline    int
	QueueCapacity     int
	QueueTTL          time.Duration
	Now               func() time.Time
	Logger            *slog.Logger
}

func (o ServiceOptions) withDefaults() ServiceOptions {
	if o.SessionTTL <= 0 {
		o.SessionTTL = 24 * time.Hour
	}
	if o.TicketTTL <= 0 {
		o.TicketTTL = 30 * time.Second
	}
	if o.QueueCapacity <= 0 {
		o.QueueCapacity = defaultQueueCapacity
	}
	if o.QueueTTL <= 0 {
		o.QueueTTL = defaultQueueTTL
	}
	if o.LoginIPLimit <= 0 {
		o.LoginIPLimit = 20
	}
	if o.LoginAccountLimit <= 0 {
		o.LoginAccountLimit = 10
	}
	if o.RegisterIPLimit <= 0 {
		o.RegisterIPLimit = 10
	}
	if o.RateWindow <= 0 {
		o.RateWindow = time.Minute
	}
	if o.Argon2.Memory == 0 {
		o.Argon2 = security.DefaultArgon2Params()
	}
	if o.Now == nil {
		o.Now = func() time.Time { return time.Now().UTC() }
	}
	o.Logger = security.NewRedactedLogger(o.Logger)
	return o
}

// ServerEntry 对外暴露的区服元数据（严格隐藏 Gate 真实 IP、端口与连接地址，防止未登录探测）。
type ServerEntry struct {
	ServerID   string   `json:"serverId"`
	Status     string   `json:"status"`
	Notice     string   `json:"notice,omitempty"`
	Transports []string `json:"transports,omitempty"`
}

// IssueTicketResult 为 Auth 签发的短期一次性入服票据，绑定单一目标 Gate 端点与传输协议。
type IssueTicketResult struct {
	Ticket    string    `json:"ticket"`
	ServerID  string    `json:"serverId"`
	Transport string    `json:"transport"`
	Endpoint  string    `json:"endpoint,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ConsumedTicket 为 Gate 原子核销票据后拿到的已认证会话身份（含单调递增 ConnGen 防旧连接回写）。
type ConsumedTicket struct {
	AccountID identity.AccountID `json:"accountId"`
	SessionID identity.SessionID `json:"sessionId"`
	ConnGen   int64              `json:"connGen"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// LoginResult is returned on successful credential verification.
// SessionToken is returned once to the caller and never logged or stored in plaintext.
type LoginResult struct {
	AccountID    identity.AccountID `json:"accountId"`
	SessionID    identity.SessionID `json:"sessionId"`
	SessionToken string             `json:"sessionToken"`
	ExpiresAt    time.Time          `json:"expiresAt"`
}

// SessionInfo describes an active validated session without exposing any secret.
type SessionInfo struct {
	AccountID identity.AccountID `json:"accountId"`
	SessionID identity.SessionID `json:"sessionId"`
	ExpiresAt time.Time          `json:"expiresAt"`
}

// RateLimitError carries the remaining backoff window for HTTP 429 responses.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e RateLimitError) Error() string { return ErrRateLimited.Error() }
func (e RateLimitError) Unwrap() error { return ErrRateLimited }

// Service 实现账号注册、登录限流、封禁、会话撤销以及一次性入服票据的签发与核销。
type Service struct {
	store        Store
	limiter      RateLimiter
	tickets      TicketStore
	opts         ServiceOptions
	logger       *slog.Logger
	stateMu      sync.RWMutex
	serverStates map[string]ServerStateOverride
}

func NewService(store Store, limiter RateLimiter, opts ServiceOptions) *Service {
	o := opts.withDefaults()
	return &Service{
		store:        store,
		limiter:      limiter,
		tickets:      o.Tickets,
		opts:         o,
		logger:       o.Logger,
		serverStates: make(map[string]ServerStateOverride),
	}
}

func (s *Service) Health(ctx context.Context) error {
	if err := s.store.Ping(ctx); err != nil {
		return ErrStoreUnavailable
	}
	if err := s.limiter.Ping(ctx); err != nil {
		return ErrStoreUnavailable
	}
	if s.tickets == nil {
		return ErrStoreUnavailable
	}
	if err := s.tickets.Ping(ctx); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

// SetServerState updates a server's operational status ("online", "busy", "maintenance") and notice.
func (s *Service) SetServerState(serverID, status, notice string) error {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return ErrServerNotFound
	}
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		st = "online"
	}
	switch st {
	case "online", "busy", "maintenance":
	default:
		return ErrInvalidServerState
	}
	s.stateMu.Lock()
	s.serverStates[serverID] = ServerStateOverride{Status: st, Notice: strings.TrimSpace(notice)}
	s.stateMu.Unlock()
	s.logger.Warn("auth server state updated", "server_id", serverID, "status", st)
	return nil
}

// GetServerState returns the current operational override (if any) for serverID.
func (s *Service) GetServerState(serverID string) (ServerStateOverride, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	st, ok := s.serverStates[serverID]
	return st, ok
}

// ListServers returns public metadata for available servers sorted by serverId (never exposing Gate addresses).
func (s *Service) ListServers(ctx context.Context) []ServerEntry {
	var out []ServerEntry
	if s.opts.Directory != nil {
		if list, err := s.opts.Directory.ListServers(ctx); err == nil {
			out = list
		}
	}
	s.stateMu.RLock()
	seen := make(map[string]bool, len(out))
	for i := range out {
		seen[out[i].ServerID] = true
		if ov, ok := s.serverStates[out[i].ServerID]; ok {
			out[i].Status = ov.Status
			out[i].Notice = ov.Notice
		}
	}
	for id, ov := range s.serverStates {
		if !seen[id] {
			out = append(out, ServerEntry{ServerID: id, Status: ov.Status, Notice: ov.Notice})
		}
	}
	s.stateMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ServerID < out[j].ServerID })
	if out == nil {
		return []ServerEntry{}
	}
	return out
}

// IssueTicket validates the caller's session, selects a single Gate endpoint for the requested transport,
// and issues a short-lived one-time admission ticket bound to (serverID, transport).
func (s *Service) IssueTicket(ctx context.Context, rawSessionToken, serverID, requestedTransport string) (*IssueTicketResult, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil, ErrServerNotFound
	}
	if ov, ok := s.GetServerState(serverID); ok && ov.Status == "maintenance" {
		return nil, ErrServerMaintenance
	}
	chosenTransport, err := NormalizeTransport(requestedTransport)
	if err != nil {
		return nil, err
	}
	var endpoint string
	if s.opts.Directory != nil {
		tr, ep, err := s.opts.Directory.PickEndpoint(ctx, serverID, chosenTransport)
		if err != nil {
			return nil, err
		}
		chosenTransport = tr
		endpoint = ep
	}
	info, err := s.ValidateSession(ctx, rawSessionToken)
	if err != nil {
		return nil, err
	}
	// If Login Queue admission control is enabled and server is at capacity, require an active
	// FIFO admission pass; otherwise enqueue the account cleanly and return QueueRequiredError.
	if s.opts.Queue != nil && s.opts.QueueMaxOnline > 0 {
		now := s.opts.Now()
		admitted, err := s.opts.Queue.ConsumeAdmission(ctx, serverID, info.AccountID, now)
		if err != nil {
			return nil, ErrStoreUnavailable
		}
		if !admitted {
			active, err := s.opts.Queue.ActiveCount(ctx, serverID)
			if err != nil {
				return nil, ErrStoreUnavailable
			}
			if active >= s.opts.QueueMaxOnline {
				st, qErr := s.opts.Queue.Enqueue(ctx, serverID, info.AccountID, s.opts.QueueCapacity, s.opts.QueueTTL, now)
				if qErr != nil {
					return nil, qErr
				}
				return nil, QueueRequiredError{Status: st}
			}
		}
	}
	acc, err := s.store.GetAccountByID(ctx, info.AccountID)
	if err != nil {
		return nil, err
	}
	rawTicket, err := GenerateOpaqueToken()
	if err != nil {
		return nil, err
	}
	now := s.opts.Now()
	expiresAt := now.Add(s.opts.TicketTTL)
	t := &Ticket{
		TicketHash:   security.HashSHA256Hex(rawTicket),
		AccountID:    info.AccountID,
		SessionID:    info.SessionID,
		TokenVersion: acc.TokenVersion,
		ServerID:     serverID,
		Transport:    chosenTransport,
		ExpiresAt:    expiresAt,
		CreatedAt:    now,
	}
	if s.tickets == nil {
		return nil, ErrStoreUnavailable
	}
	if err := s.tickets.StoreTicket(ctx, t, s.opts.TicketTTL); err != nil {
		return nil, ErrStoreUnavailable
	}
	s.logger.Info("auth ticket issued", "account_id", int64(info.AccountID), "session_id", string(info.SessionID), "server_id", serverID, "transport", chosenTransport)
	return &IssueTicketResult{
		Ticket:    rawTicket,
		ServerID:  serverID,
		Transport: chosenTransport,
		Endpoint:  endpoint,
		ExpiresAt: expiresAt,
	}, nil
}

// ConsumeTicket atomically validates and consumes a one-time admission ticket for (expectedServerID, expectedTransport).
func (s *Service) ConsumeTicket(ctx context.Context, rawTicket, expectedServerID, expectedTransport string) (*ConsumedTicket, error) {
	expectedServerID = strings.TrimSpace(expectedServerID)
	if rawTicket == "" || expectedServerID == "" {
		return nil, ErrTicketInvalid
	}
	if s.tickets == nil {
		return nil, ErrStoreUnavailable
	}
	now := s.opts.Now()
	t, err := s.tickets.ConsumeTicket(ctx, security.HashSHA256Hex(rawTicket), now)
	if err != nil {
		return nil, err
	}
	if t.ServerID != expectedServerID {
		s.logger.Warn("auth ticket rejected wrong server", "account_id", int64(t.AccountID), "expected_server", expectedServerID, "ticket_server", t.ServerID)
		return nil, ErrTicketWrongServer
	}
	if t.Transport != "" && strings.TrimSpace(expectedTransport) != "" {
		normExp, err := NormalizeTransport(expectedTransport)
		if err != nil || normExp != t.Transport {
			s.logger.Warn("auth ticket rejected wrong transport", "account_id", int64(t.AccountID), "expected_transport", expectedTransport, "ticket_transport", t.Transport)
			return nil, ErrTicketWrongTransport
		}
	}
	acc, err := s.store.GetAccountByID(ctx, t.AccountID)
	if err != nil {
		return nil, err
	}
	if acc.IsBanned(now) {
		return nil, ErrAccountBanned
	}
	if acc.TokenVersion != t.TokenVersion {
		return nil, ErrSessionRevoked
	}
	sess, err := s.store.GetSessionByID(ctx, t.SessionID)
	if err != nil {
		return nil, err
	}
	if sess.Revoked || sess.TokenVersion != acc.TokenVersion {
		return nil, ErrSessionRevoked
	}
	if !now.Before(sess.ExpiresAt) {
		return nil, ErrSessionExpired
	}
	connGen, err := s.store.NextConnGen(ctx, acc.ID)
	if err != nil {
		return nil, err
	}
	s.logger.Info("auth ticket consumed", "account_id", int64(acc.ID), "session_id", string(t.SessionID), "server_id", expectedServerID, "conn_gen", connGen)
	return &ConsumedTicket{
		AccountID: acc.ID,
		SessionID: t.SessionID,
		ConnGen:   connGen,
		ExpiresAt: sess.ExpiresAt,
	}, nil
}

func normalizeUsername(raw string) (lower, display string, err error) {
	display = strings.TrimSpace(raw)
	if len(display) < 3 || len(display) > 32 {
		return "", "", ErrInvalidUsername
	}
	for i := 0; i < len(display); i++ {
		c := display[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
		if !ok {
			return "", "", ErrInvalidUsername
		}
	}
	return strings.ToLower(display), display, nil
}

func validatePassword(password string) error {
	if len(password) < 8 || len(password) > 128 {
		return ErrInvalidPassword
	}
	return nil
}

// EnqueueServer places an authenticated account into the FIFO login queue for serverID.
func (s *Service) EnqueueServer(ctx context.Context, rawSessionToken, serverID string) (QueueStatus, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return QueueStatus{}, ErrServerNotFound
	}
	info, err := s.ValidateSession(ctx, rawSessionToken)
	if err != nil {
		return QueueStatus{}, err
	}
	if s.opts.Queue == nil {
		return QueueStatus{ServerID: serverID, Admitted: true}, nil
	}
	return s.opts.Queue.Enqueue(ctx, serverID, info.AccountID, s.opts.QueueCapacity, s.opts.QueueTTL, s.opts.Now())
}

// QueueStatusFor returns the caller's current FIFO queue position for serverID.
func (s *Service) QueueStatusFor(ctx context.Context, rawSessionToken, serverID string) (QueueStatus, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return QueueStatus{}, ErrServerNotFound
	}
	info, err := s.ValidateSession(ctx, rawSessionToken)
	if err != nil {
		return QueueStatus{}, err
	}
	if s.opts.Queue == nil {
		return QueueStatus{ServerID: serverID, Admitted: true}, nil
	}
	return s.opts.Queue.Status(ctx, serverID, info.AccountID, s.opts.Now())
}

// LeaveQueue removes the caller from serverID's FIFO waiting queue.
func (s *Service) LeaveQueue(ctx context.Context, rawSessionToken, serverID string) error {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return ErrServerNotFound
	}
	info, err := s.ValidateSession(ctx, rawSessionToken)
	if err != nil {
		return err
	}
	if s.opts.Queue == nil {
		return nil
	}
	return s.opts.Queue.Leave(ctx, serverID, info.AccountID)
}

func (s *Service) checkRate(ctx context.Context, key string, limit int, now time.Time) error {
	allowed, retryAfter, err := s.limiter.Allow(ctx, key, limit, s.opts.RateWindow, now)
	if err != nil {
		return ErrStoreUnavailable
	}
	if !allowed {
		return RateLimitError{RetryAfter: retryAfter}
	}
	return nil
}

// Register creates a new account with a unique case-insensitive username and Argon2id password hash.
func (s *Service) Register(ctx context.Context, username, password, clientIP string) (*Account, error) {
	now := s.opts.Now()
	if err := s.checkRate(ctx, "reg:ip:"+clientIP, s.opts.RegisterIPLimit, now); err != nil {
		s.logger.Warn("auth register rate limited", "ip", clientIP)
		return nil, err
	}
	lower, display, err := normalizeUsername(username)
	if err != nil {
		return nil, err
	}
	if err := validatePassword(password); err != nil {
		return nil, err
	}
	hash, err := security.HashPassword(password, s.opts.Argon2)
	if err != nil {
		return nil, err
	}
	acc, err := s.store.CreateAccount(ctx, lower, display, hash, now)
	if err != nil {
		return nil, err
	}
	s.logger.Info("auth account created", "account_id", int64(acc.ID), "username", acc.Username, "ip", clientIP)
	return acc, nil
}

// Login verifies credentials, enforces rate limits and ban checks, and issues a new session.
func (s *Service) Login(ctx context.Context, username, password, clientIP string) (*LoginResult, error) {
	now := s.opts.Now()
	if err := s.checkRate(ctx, "login:ip:"+clientIP, s.opts.LoginIPLimit, now); err != nil {
		s.logger.Warn("auth login rate limited by ip", "ip", clientIP)
		return nil, err
	}
	lower, _, err := normalizeUsername(username)
	if err != nil {
		security.DummyVerify(password, s.opts.Argon2)
		return nil, ErrInvalidCredentials
	}
	if err := s.checkRate(ctx, "login:user:"+lower, s.opts.LoginAccountLimit, now); err != nil {
		s.logger.Warn("auth login rate limited by account", "username", lower, "ip", clientIP)
		return nil, err
	}
	if len(password) == 0 || len(password) > 128 {
		security.DummyVerify(password, s.opts.Argon2)
		return nil, ErrInvalidCredentials
	}
	acc, err := s.store.GetAccountByUsername(ctx, lower)
	if errors.Is(err, ErrAccountNotFound) {
		security.DummyVerify(password, s.opts.Argon2)
		s.logger.Warn("auth login rejected", "reason", "unknown_account", "ip", clientIP)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	matched, err := security.VerifyPassword(password, acc.PasswordHash)
	if err != nil || !matched {
		s.logger.Warn("auth login rejected", "reason", "bad_password", "account_id", int64(acc.ID), "ip", clientIP)
		return nil, ErrInvalidCredentials
	}
	if acc.IsBanned(now) {
		s.logger.Warn("auth login rejected", "reason", "banned", "account_id", int64(acc.ID), "ip", clientIP)
		return nil, ErrAccountBanned
	}
	rawToken, err := GenerateOpaqueToken()
	if err != nil {
		return nil, err
	}
	sessionID, err := GenerateSessionID()
	if err != nil {
		return nil, err
	}
	sess := &Session{
		SessionID:    sessionID,
		TokenHash:    security.HashSHA256Hex(rawToken),
		AccountID:    acc.ID,
		TokenVersion: acc.TokenVersion,
		ExpiresAt:    now.Add(s.opts.SessionTTL),
		CreatedAt:    now,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return nil, ErrStoreUnavailable
	}
	s.logger.Info("auth login succeeded", "account_id", int64(acc.ID), "session_id", string(sessionID), "ip", clientIP)
	return &LoginResult{
		AccountID:    acc.ID,
		SessionID:    sessionID,
		SessionToken: rawToken,
		ExpiresAt:    sess.ExpiresAt,
	}, nil
}

// ValidateSession verifies a bearer session token against session revocation, expiry, account ban, and tokenVersion.
func (s *Service) ValidateSession(ctx context.Context, rawToken string) (*SessionInfo, error) {
	if rawToken == "" {
		return nil, ErrSessionNotFound
	}
	now := s.opts.Now()
	sess, err := s.store.GetSessionByTokenHash(ctx, security.HashSHA256Hex(rawToken))
	if err != nil {
		return nil, err
	}
	if sess.Revoked {
		return nil, ErrSessionRevoked
	}
	if !now.Before(sess.ExpiresAt) {
		return nil, ErrSessionExpired
	}
	acc, err := s.store.GetAccountByID(ctx, sess.AccountID)
	if err != nil {
		return nil, err
	}
	if acc.IsBanned(now) {
		return nil, ErrAccountBanned
	}
	if sess.TokenVersion != acc.TokenVersion {
		return nil, ErrSessionRevoked
	}
	return &SessionInfo{
		AccountID: sess.AccountID,
		SessionID: sess.SessionID,
		ExpiresAt: sess.ExpiresAt,
	}, nil
}

// Logout revokes the caller's session token.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return ErrSessionNotFound
	}
	now := s.opts.Now()
	if err := s.store.RevokeSessionByTokenHash(ctx, security.HashSHA256Hex(rawToken), now); err != nil {
		return err
	}
	s.logger.Info("auth session logged out")
	return nil
}

// BanAccount bans an account and revokes all of its active sessions.
func (s *Service) BanAccount(ctx context.Context, id identity.AccountID, reason string, duration time.Duration) error {
	now := s.opts.Now()
	var until *time.Time
	if duration > 0 {
		u := now.Add(duration)
		until = &u
	}
	if err := s.store.BanAccount(ctx, id, strings.TrimSpace(reason), until, now); err != nil {
		return err
	}
	s.logger.Warn("auth account banned", "account_id", int64(id), "has_expiry", until != nil)
	return nil
}

// UnbanAccount lifts an active ban without restoring previously revoked sessions.
func (s *Service) UnbanAccount(ctx context.Context, id identity.AccountID) error {
	now := s.opts.Now()
	if err := s.store.UnbanAccount(ctx, id, now); err != nil {
		return err
	}
	s.logger.Info("auth account unbanned", "account_id", int64(id))
	return nil
}

// RevokeAccountSessions invalidates all active sessions belonging to an account.
func (s *Service) RevokeAccountSessions(ctx context.Context, id identity.AccountID) error {
	now := s.opts.Now()
	if err := s.store.RevokeAccountSessions(ctx, id, now); err != nil {
		return err
	}
	s.logger.Warn("auth account sessions revoked", "account_id", int64(id))
	return nil
}

// RevokeSession invalidates a single session by its public SessionID.
func (s *Service) RevokeSession(ctx context.Context, sessionID identity.SessionID) error {
	if sessionID == "" {
		return ErrSessionNotFound
	}
	now := s.opts.Now()
	if err := s.store.RevokeSessionByID(ctx, sessionID, now); err != nil {
		return err
	}
	s.logger.Warn("auth session revoked", "session_id", string(sessionID))
	return nil
}

func toAccountSummary(acc *Account, now time.Time) *AccountSummary {
	if acc == nil {
		return nil
	}
	return &AccountSummary{
		AccountID:    acc.ID,
		Username:     acc.Username,
		Banned:       acc.IsBanned(now),
		BanReason:    acc.BanReason,
		BanUntil:     acc.BanUntil,
		TokenVersion: acc.TokenVersion,
		CreatedAt:    acc.CreatedAt,
	}
}

// GetAccountSummaryByID returns sanitized account metadata for GM/Ops lookup.
func (s *Service) GetAccountSummaryByID(ctx context.Context, id identity.AccountID) (*AccountSummary, error) {
	acc, err := s.store.GetAccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return toAccountSummary(acc, s.opts.Now()), nil
}

// GetAccountSummaryByUsername returns sanitized account metadata by case-insensitive username.
func (s *Service) GetAccountSummaryByUsername(ctx context.Context, username string) (*AccountSummary, error) {
	lower, _, err := normalizeUsername(username)
	if err != nil {
		return nil, ErrAccountNotFound
	}
	acc, err := s.store.GetAccountByUsername(ctx, lower)
	if err != nil {
		return nil, err
	}
	return toAccountSummary(acc, s.opts.Now()), nil
}
