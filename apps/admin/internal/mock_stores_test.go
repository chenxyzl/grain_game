package internal

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
)

// Test-only in-memory doubles physically isolated in *_test.go (never compiled into production binaries).

type mockAdminStore struct {
	mu        sync.Mutex
	users     map[string]*AdminUser
	roles     map[string]*AdminRole
	apiKeys   map[string]*AdminAPIKey
	approvals map[string]*ApprovalTicket
}

func newMockAdminStore() *mockAdminStore {
	return &mockAdminStore{
		users:     make(map[string]*AdminUser),
		roles:     make(map[string]*AdminRole),
		apiKeys:   make(map[string]*AdminAPIKey),
		approvals: make(map[string]*ApprovalTicket),
	}
}

func (m *mockAdminStore) Ping(context.Context) error { return nil }
func (m *mockAdminStore) Close() error               { return nil }

func (m *mockAdminStore) EnsureBuiltInRoles(_ context.Context, roles []AdminRole) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range roles {
		if _, ok := m.roles[r.Name]; !ok {
			cp := r
			cp.Permissions = slices.Clone(r.Permissions)
			m.roles[r.Name] = &cp
		}
	}
	return nil
}

func (m *mockAdminStore) CountUsers(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.users)), nil
}

func cloneUser(u *AdminUser) *AdminUser {
	cp := *u
	cp.Roles = slices.Clone(u.Roles)
	cp.AllowedServers = slices.Clone(u.AllowedServers)
	return &cp
}

func (m *mockAdminStore) CreateUser(_ context.Context, user *AdminUser) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	lower := strings.ToLower(strings.TrimSpace(user.Username))
	for _, existing := range m.users {
		if existing.UsernameLower == lower {
			return ErrAlreadyExists
		}
	}
	cp := cloneUser(user)
	cp.UsernameLower = lower
	m.users[cp.ID] = cp
	return nil
}

func (m *mockAdminStore) GetUserByID(_ context.Context, id string) (*AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneUser(u), nil
}

func (m *mockAdminStore) GetUserByUsername(_ context.Context, username string) (*AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lower := strings.ToLower(strings.TrimSpace(username))
	for _, u := range m.users {
		if u.UsernameLower == lower {
			return cloneUser(u), nil
		}
	}
	return nil, ErrNotFound
}

func (m *mockAdminStore) ListUsers(context.Context) ([]AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AdminUser, 0, len(m.users))
	for _, u := range m.users {
		out = append(out, *cloneUser(u))
	}
	return out, nil
}

func (m *mockAdminStore) UpdateUser(_ context.Context, user *AdminUser) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[user.ID]; !ok {
		return ErrNotFound
	}
	lower := strings.ToLower(strings.TrimSpace(user.Username))
	for id, existing := range m.users {
		if id != user.ID && existing.UsernameLower == lower {
			return ErrAlreadyExists
		}
	}
	cp := cloneUser(user)
	cp.UsernameLower = lower
	m.users[cp.ID] = cp
	return nil
}

func (m *mockAdminStore) DeleteUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[id]; !ok {
		return ErrNotFound
	}
	delete(m.users, id)
	return nil
}

func (m *mockAdminStore) ListRoles(context.Context) ([]AdminRole, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AdminRole, 0, len(m.roles))
	for _, r := range m.roles {
		cp := *r
		cp.Permissions = slices.Clone(r.Permissions)
		out = append(out, cp)
	}
	return out, nil
}

func (m *mockAdminStore) GetRole(_ context.Context, name string) (*AdminRole, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.roles[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *r
	cp.Permissions = slices.Clone(r.Permissions)
	return &cp, nil
}

func (m *mockAdminStore) UpsertRole(_ context.Context, role *AdminRole) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *role
	cp.Permissions = slices.Clone(role.Permissions)
	m.roles[cp.Name] = &cp
	return nil
}

func (m *mockAdminStore) DeleteRole(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.roles[name]
	if !ok {
		return ErrNotFound
	}
	if r.System {
		return ErrSystemRole
	}
	delete(m.roles, name)
	return nil
}

func (m *mockAdminStore) CreateAPIKey(_ context.Context, key *AdminAPIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.apiKeys {
		if existing.KeyHash == key.KeyHash {
			return ErrAlreadyExists
		}
	}
	cp := *key
	cp.Scopes = slices.Clone(key.Scopes)
	cp.AllowedServers = slices.Clone(key.AllowedServers)
	m.apiKeys[cp.ID] = &cp
	return nil
}

func (m *mockAdminStore) GetAPIKeyByHash(_ context.Context, keyHash string) (*AdminAPIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.apiKeys {
		if k.KeyHash == keyHash {
			cp := *k
			cp.Scopes = slices.Clone(k.Scopes)
			cp.AllowedServers = slices.Clone(k.AllowedServers)
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *mockAdminStore) ListAPIKeys(context.Context) ([]AdminAPIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AdminAPIKey, 0, len(m.apiKeys))
	for _, k := range m.apiKeys {
		cp := *k
		cp.Scopes = slices.Clone(k.Scopes)
		cp.AllowedServers = slices.Clone(k.AllowedServers)
		out = append(out, cp)
	}
	return out, nil
}

func (m *mockAdminStore) RevokeAPIKey(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.apiKeys[id]
	if !ok {
		return ErrNotFound
	}
	k.Revoked = true
	t := now
	k.RevokedAt = &t
	return nil
}

func (m *mockAdminStore) TouchAPIKey(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.apiKeys[id]; ok {
		t := now
		k.LastUsedAt = &t
	}
	return nil
}

func (m *mockAdminStore) CreateApproval(_ context.Context, ticket *ApprovalTicket) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *ticket
	cp.Payload = slices.Clone(ticket.Payload)
	m.approvals[cp.ID] = &cp
	return nil
}

func (m *mockAdminStore) GetApproval(_ context.Context, id string) (*ApprovalTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.approvals[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *t
	return &cp, nil
}

func (m *mockAdminStore) ListApprovals(_ context.Context, status ApprovalStatus, limit int) ([]ApprovalTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ApprovalTicket, 0, len(m.approvals))
	for _, t := range m.approvals {
		if status != "" && t.Status != status {
			continue
		}
		out = append(out, *t)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *mockAdminStore) ClaimApprovalForExecution(_ context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.approvals[id]
	if !ok {
		return nil, ErrNotFound
	}
	if t.RequesterID == approverID {
		return nil, ErrSelfApproval
	}
	if t.Status != ApprovalPending || !t.ExpiresAt.After(now) {
		return nil, ErrApprovalConflict
	}
	t.Status = ApprovalApproved
	t.ApproverID = approverID
	t.ApproverName = approverName
	t.ReviewComment = comment
	t.UpdatedAt = now
	cp := *t
	return &cp, nil
}

func (m *mockAdminStore) CompleteApproval(_ context.Context, id string, status ApprovalStatus, result json.RawMessage, errMsg string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.approvals[id]
	if !ok {
		return ErrNotFound
	}
	t.Status = status
	t.Result = slices.Clone(result)
	t.Error = errMsg
	t.UpdatedAt = now
	execAt := now
	t.ExecutedAt = &execAt
	return nil
}

func (m *mockAdminStore) RejectApproval(_ context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.approvals[id]
	if !ok {
		return nil, ErrNotFound
	}
	if t.RequesterID == approverID {
		return nil, ErrSelfApproval
	}
	if t.Status != ApprovalPending {
		return nil, ErrApprovalConflict
	}
	t.Status = ApprovalRejected
	t.ApproverID = approverID
	t.ApproverName = approverName
	t.ReviewComment = comment
	t.UpdatedAt = now
	cp := *t
	return &cp, nil
}

func (m *mockAdminStore) CancelApproval(_ context.Context, id, requesterID string, now time.Time) (*ApprovalTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.approvals[id]
	if !ok {
		return nil, ErrApprovalConflict
	}
	if t.Status != ApprovalPending || t.RequesterID != requesterID {
		return nil, ErrApprovalConflict
	}
	t.Status = ApprovalCancelled
	t.UpdatedAt = now
	cp := *t
	return &cp, nil
}

type mockSessionStore struct {
	mu       sync.Mutex
	sessions map[string]*AdminSession
}

func newMockSessionStore() *mockSessionStore {
	return &mockSessionStore{sessions: make(map[string]*AdminSession)}
}

func (m *mockSessionStore) Ping(context.Context) error { return nil }
func (m *mockSessionStore) Close() error               { return nil }

func (m *mockSessionStore) CreateSession(_ context.Context, sess *AdminSession, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *sess
	m.sessions[sess.ID] = &cp
	return nil
}

func (m *mockSessionStore) GetSession(_ context.Context, sid string) (*AdminSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sid]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *s
	return &cp, nil
}

func (m *mockSessionStore) TouchSession(ctx context.Context, sess *AdminSession, ttl time.Duration) error {
	return m.CreateSession(ctx, sess, ttl)
}

func (m *mockSessionStore) DeleteSession(_ context.Context, sid, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sid)
	return nil
}

func (m *mockSessionStore) RevokeUserSessions(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, s := range m.sessions {
		if s.UserID == userID {
			delete(m.sessions, sid)
		}
	}
	return nil
}

type mockRateLimiter struct {
	mu     sync.Mutex
	counts map[string]int
}

func newMockRateLimiter() *mockRateLimiter {
	return &mockRateLimiter{counts: make(map[string]int)}
}

func (m *mockRateLimiter) Close() error { return nil }

func (m *mockRateLimiter) Allow(_ context.Context, key string, limit int, window time.Duration, _ time.Time) (bool, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[key]++
	if m.counts[key] > limit {
		return false, window, nil
	}
	return true, 0, nil
}

type stubAuthBackend struct {
	mu       sync.Mutex
	accounts map[identity.AccountID]*authclient.AccountSummary
	states   map[string]string
}

func (a *stubAuthBackend) ListServers(context.Context) ([]authclient.ServerEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.states["s1"]
	if st == "" {
		st = "online"
	}
	return []authclient.ServerEntry{{ServerID: "s1", Status: st, Transports: []string{"kcp", "tcp", "ws"}}}, nil
}

func (a *stubAuthBackend) AdminGetAccountByID(_ context.Context, id identity.AccountID) (*authclient.AccountSummary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accounts[id], nil
}

func (a *stubAuthBackend) AdminGetAccountByUsername(_ context.Context, username string) (*authclient.AccountSummary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, acc := range a.accounts {
		if acc.Username == username {
			return acc, nil
		}
	}
	return nil, authclient.ErrUnauthorized
}

func (a *stubAuthBackend) AdminBanAccount(_ context.Context, id identity.AccountID, reason string, _ int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acc := a.accounts[id]; acc != nil {
		acc.Banned = true
		acc.BanReason = reason
	}
	return nil
}

func (a *stubAuthBackend) AdminUnbanAccount(_ context.Context, id identity.AccountID) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acc := a.accounts[id]; acc != nil {
		acc.Banned = false
		acc.BanReason = ""
	}
	return nil
}

func (a *stubAuthBackend) AdminRevokeAccount(context.Context, identity.AccountID) error { return nil }

func (a *stubAuthBackend) AdminSetServerState(_ context.Context, serverID, status, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.states == nil {
		a.states = make(map[string]string)
	}
	a.states[serverID] = status
	return nil
}

type stubClusterBackend struct {
	mu         sync.Mutex
	calls      []string
	goldExecs  atomic.Int64
	lastOpsCfg *pbi.OpsRuntimeConfig
	tableAcks  []TableNodeAckView
}

func (c *stubClusterBackend) GameAdminCall(_ context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error) {
	c.mu.Lock()
	c.calls = append(c.calls, cmd.Action)
	c.mu.Unlock()
	if cmd.Action == "adjust_gold" {
		c.goldExecs.Add(1)
	}
	payload, _ := json.Marshal(map[string]any{"ok": true, "action": cmd.Action, "operator": cmd.Operator})
	return &pbi.AdminReply{Code: 0, Payload: payload}, nil
}

func (c *stubClusterBackend) PublishOpsConfig(cfg *pbi.OpsRuntimeConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastOpsCfg = cfg
	return nil
}

func (c *stubClusterBackend) ClusterNodes(context.Context) ([]ClusterNodeInfo, error) {
	return []ClusterNodeInfo{{NodeID: 1, Addr: "127.0.0.1:10001", Kinds: []string{common.PlayerKind, common.AccountKind}}}, nil
}

func (c *stubClusterBackend) GateEndpoints(context.Context) ([]GateEndpointView, error) {
	return []GateEndpointView{{Key: "gate/1", Rec: common.GateEndpointRecord{ServerID: "s1", WS: "wss://127.0.0.1:8444/ws"}}}, nil
}

func (c *stubClusterBackend) TableVersions(context.Context) ([]TableNodeAckView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tableAcks) > 0 {
		return slices.Clone(c.tableAcks), nil
	}
	return []TableNodeAckView{{
		Key: "game/1",
		Ack: common.TableNodeAckRecord{
			NodeID:    1,
			Role:      common.OpsTargetGame,
			Version:   "v1.0.0",
			SHA256:    "abc123",
			FileCount: 6,
		},
	}}, nil
}
