package internal

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Atomic RBAC permission codes (resource:action).
const (
	PermPlayerRead          = "player:read"
	PermPlayerModerate      = "player:moderate"
	PermPlayerAssetGrant    = "player:asset_grant"
	PermPlayerDelete        = "player:delete"
	PermMailSendDirect      = "mail:send_direct"
	PermMailSendBroadcast   = "mail:send_broadcast"
	PermOpsClusterRead      = "ops:cluster_read"
	PermOpsMaintenance      = "ops:maintenance"
	PermOpsRuntimeConfig    = "ops:runtime_config"
	PermAuditRead           = "audit:read"
	PermAdminUserManage     = "admin:user_manage"
	PermAdminRoleManage     = "admin:role_manage"
	PermAdminApprovalReview = "admin:approval_review"
	PermAdminAPIKeyManage   = "admin:apikey_manage"
)

// Built-in role identifiers.
const (
	RoleSuperAdmin  = "super_admin"
	RoleViewer      = "viewer"
	RoleGMJunior    = "gm_junior"
	RoleGMSenior    = "gm_senior"
	RoleOpsOperator = "ops_operator"
	RoleApprover    = "approver"
)

// PermissionMeta describes an atomic permission for UI rendering and validation.
type PermissionMeta struct {
	Code  string `json:"code"`
	Group string `json:"group"`
	Label string `json:"label"`
}

var allPermissions = []PermissionMeta{
	{Code: PermPlayerRead, Group: "gm", Label: "玩家账号与角色查询"},
	{Code: PermPlayerModerate, Group: "gm", Label: "玩家封禁、解封与强制踢下线"},
	{Code: PermPlayerAssetGrant, Group: "gm", Label: "道具发放/回收与金币调整"},
	{Code: PermPlayerDelete, Group: "gm", Label: "角色软注销（高危需审批）"},
	{Code: PermMailSendDirect, Group: "gm", Label: "发送定向邮件与删除邮件"},
	{Code: PermMailSendBroadcast, Group: "gm", Label: "全服广播邮件（高危需审批）"},
	{Code: PermOpsClusterRead, Group: "ops", Label: "集群拓扑与指标监控查看"},
	{Code: PermOpsMaintenance, Group: "ops", Label: "区服维护开关、全服公告与清场"},
	{Code: PermOpsRuntimeConfig, Group: "ops", Label: "运行时参数免重启热调控"},
	{Code: PermAuditRead, Group: "audit", Label: "查看操作审计日志"},
	{Code: PermAdminUserManage, Group: "admin", Label: "管理员账号增删改、启停与重置安全状态"},
	{Code: PermAdminRoleManage, Group: "admin", Label: "RBAC 角色与权限矩阵管理"},
	{Code: PermAdminApprovalReview, Group: "admin", Label: "高危操作审批中心复核（Maker-Checker）"},
	{Code: PermAdminAPIKeyManage, Group: "admin", Label: "机器 Scoped API Key 签发与吊销"},
}

// AllPermissions returns a defensive copy of all atomic permission definitions.
func AllPermissions() []PermissionMeta {
	out := make([]PermissionMeta, len(allPermissions))
	copy(out, allPermissions)
	return out
}

// AllPermissionCodes returns every valid permission code.
func AllPermissionCodes() []string {
	out := make([]string, len(allPermissions))
	for i, p := range allPermissions {
		out[i] = p.Code
	}
	return out
}

// ValidPermission checks whether code is a registered atomic permission.
func ValidPermission(code string) bool {
	for _, p := range allPermissions {
		if p.Code == code {
			return true
		}
	}
	return false
}

// SanitizePermissions deduplicates and validates a slice of permission codes.
func SanitizePermissions(in []string) ([]string, bool) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if !ValidPermission(c) {
			return nil, false
		}
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out, true
}

// AdminRole defines a named set of atomic RBAC permissions stored in MongoDB.
type AdminRole struct {
	Name        string    `bson:"_id" json:"name"`
	Description string    `bson:"description" json:"description"`
	Permissions []string  `bson:"permissions" json:"permissions"`
	System      bool      `bson:"system" json:"system"`
	CreatedAt   time.Time `bson:"createdAt" json:"createdAt"`
	UpdatedAt   time.Time `bson:"updatedAt" json:"updatedAt"`
}

// BuiltInRoles returns the six default system roles seeded idempotently on startup.
func BuiltInRoles(now time.Time) []AdminRole {
	return []AdminRole{
		{
			Name:        RoleSuperAdmin,
			Description: "超级管理员：拥有全部 GM、Ops 与系统治理权限",
			Permissions: AllPermissionCodes(),
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleViewer,
			Description: "只读观察员/客服：仅可查询玩家信息、集群状态与审计日志",
			Permissions: []string{PermPlayerRead, PermOpsClusterRead, PermAuditRead},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleGMJunior,
			Description: "初级 GM：玩家查询、封禁/解封与踢下线",
			Permissions: []string{PermPlayerRead, PermPlayerModerate},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleGMSenior,
			Description: "高级 GM：完整玩家管理、资产发放、邮件与高危提单权限",
			Permissions: []string{
				PermPlayerRead, PermPlayerModerate, PermPlayerAssetGrant,
				PermPlayerDelete, PermMailSendDirect, PermMailSendBroadcast, PermAuditRead,
			},
			System:    true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			Name:        RoleOpsOperator,
			Description: "游戏运维（Ops）：集群总览、维护开关、全服广播清场与热调控",
			Permissions: []string{PermOpsClusterRead, PermOpsMaintenance, PermOpsRuntimeConfig, PermAuditRead},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleApprover,
			Description: "安全复核员（Checker）：只读巡检与高危操作审批中心复核",
			Permissions: []string{PermPlayerRead, PermOpsClusterRead, PermAuditRead, PermAdminApprovalReview},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}
}

// AdminUser represents a real-name administrative employee account stored in MongoDB.
// Secret fields (PasswordHash, TOTPSecret) are tagged json:"-" so they never serialize to API responses.
type AdminUser struct {
	ID                 string     `bson:"_id" json:"id"`
	Username           string     `bson:"username" json:"username"`
	UsernameLower      string     `bson:"usernameLower" json:"-"`
	DisplayName        string     `bson:"displayName" json:"displayName"`
	PasswordHash       string     `bson:"passwordHash" json:"-"`
	Roles              []string   `bson:"roles" json:"roles"`
	AllowedServers     []string   `bson:"allowedServers" json:"allowedServers"`
	Enabled            bool       `bson:"enabled" json:"enabled"`
	MustChangePassword bool       `bson:"mustChangePassword" json:"mustChangePassword"`
	TOTPSecret         string     `bson:"totpSecret,omitempty" json:"-"`
	TOTPEnabled        bool       `bson:"totpEnabled" json:"totpEnabled"`
	PermVersion        int64      `bson:"permVersion" json:"permVersion"`
	LastLoginAt        *time.Time `bson:"lastLoginAt,omitempty" json:"lastLoginAt,omitempty"`
	CreatedAt          time.Time  `bson:"createdAt" json:"createdAt"`
	UpdatedAt          time.Time  `bson:"updatedAt" json:"updatedAt"`
}

// AdminAPIKey represents a scoped machine-to-machine API key (only SHA-256 hash is stored).
type AdminAPIKey struct {
	ID             string     `bson:"_id" json:"id"`
	Name           string     `bson:"name" json:"name"`
	KeyPrefix      string     `bson:"keyPrefix" json:"keyPrefix"`
	KeyHash        string     `bson:"keyHash" json:"-"`
	Scopes         []string   `bson:"scopes" json:"scopes"`
	AllowedServers []string   `bson:"allowedServers" json:"allowedServers"`
	CreatedBy      string     `bson:"createdBy" json:"createdBy"`
	ExpiresAt      *time.Time `bson:"expiresAt,omitempty" json:"expiresAt,omitempty"`
	Revoked        bool       `bson:"revoked" json:"revoked"`
	RevokedAt      *time.Time `bson:"revokedAt,omitempty" json:"revokedAt,omitempty"`
	LastUsedAt     *time.Time `bson:"lastUsedAt,omitempty" json:"lastUsedAt,omitempty"`
	CreatedAt      time.Time  `bson:"createdAt" json:"createdAt"`
}

// ApprovalStatus tracks the Maker-Checker lifecycle of a high-risk operation ticket.
type ApprovalStatus string

const (
	ApprovalPending   ApprovalStatus = "pending"
	ApprovalApproved  ApprovalStatus = "approved"
	ApprovalRejected  ApprovalStatus = "rejected"
	ApprovalCancelled ApprovalStatus = "cancelled"
	ApprovalExecuted  ApprovalStatus = "executed"
	ApprovalFailed    ApprovalStatus = "failed"
)

// ApprovalTicket persists a pending or resolved high-risk operation awaiting second-person approval.
type ApprovalTicket struct {
	ID            string          `bson:"_id" json:"id"`
	Action        string          `bson:"action" json:"action"`
	Domain        string          `bson:"domain" json:"domain"` // "gm" | "ops"
	Target        string          `bson:"target" json:"target"`
	ServerID      string          `bson:"serverId,omitempty" json:"serverId,omitempty"`
	Payload       json.RawMessage `bson:"payload" json:"payload"`
	Summary       string          `bson:"summary" json:"summary"`
	Reason        string          `bson:"reason" json:"reason"`
	Status        ApprovalStatus  `bson:"status" json:"status"`
	RequesterID   string          `bson:"requesterId" json:"requesterId"`
	RequesterName string          `bson:"requesterName" json:"requesterName"`
	ApproverID    string          `bson:"approverId,omitempty" json:"approverId,omitempty"`
	ApproverName  string          `bson:"approverName,omitempty" json:"approverName,omitempty"`
	ReviewComment string          `bson:"reviewComment,omitempty" json:"reviewComment,omitempty"`
	Result        json.RawMessage `bson:"result,omitempty" json:"result,omitempty"`
	Error         string          `bson:"error,omitempty" json:"error,omitempty"`
	CreatedAt     time.Time       `bson:"createdAt" json:"createdAt"`
	UpdatedAt     time.Time       `bson:"updatedAt" json:"updatedAt"`
	ExpiresAt     time.Time       `bson:"expiresAt" json:"expiresAt"`
	ExecutedAt    *time.Time      `bson:"executedAt,omitempty" json:"executedAt,omitempty"`
}

// AdminSession is the stateful human session persisted in Redis.
type AdminSession struct {
	ID           string    `json:"id"`
	UserID       string    `json:"userId"`
	Username     string    `json:"username"`
	CSRFToken    string    `json:"csrfToken"`
	PermVersion  int64     `json:"permVersion"`
	RemoteIP     string    `json:"remoteIp"`
	UserAgent    string    `json:"userAgent"`
	CreatedAt    time.Time `json:"createdAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// Principal is the authenticated human operator or service API key attached to each request.
type Principal struct {
	OperatorType       string              `json:"operatorType"` // "human" | "service"
	ID                 string              `json:"id"`
	Username           string              `json:"username"`
	DisplayName        string              `json:"displayName"`
	Roles              []string            `json:"roles"`
	Permissions        map[string]struct{} `json:"-"`
	PermissionList     []string            `json:"permissions"`
	AllowedServers     []string            `json:"allowedServers"`
	MustChangePassword bool                `json:"mustChangePassword"`
	TOTPEnabled        bool                `json:"totpEnabled"`
	RequireMFA         bool                `json:"requireMfa"`
	SessionID          string              `json:"-"`
	CSRFToken          string              `json:"csrfToken,omitempty"`
}

// HasPerm checks whether the principal holds the given atomic permission.
func (p *Principal) HasPerm(perm string) bool {
	if p == nil {
		return false
	}
	_, ok := p.Permissions[perm]
	return ok
}

// CanAccessServer verifies whether the principal is allowed to operate on serverID.
// Empty AllowedServers or "*" grants global access across all game servers.
func (p *Principal) CanAccessServer(serverID string) bool {
	if p == nil {
		return false
	}
	if serverID == "" || len(p.AllowedServers) == 0 {
		return true
	}
	for _, s := range p.AllowedServers {
		if s == "*" || strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(serverID)) {
			return true
		}
	}
	return false
}

// ResolvePermissions unions all permissions granted by roleNames using roleMap.
func ResolvePermissions(roleNames []string, roleMap map[string]AdminRole) (map[string]struct{}, []string) {
	set := make(map[string]struct{})
	for _, rn := range roleNames {
		if r, ok := roleMap[rn]; ok {
			for _, perm := range r.Permissions {
				if ValidPermission(perm) {
					set[perm] = struct{}{}
				}
			}
		}
	}
	list := make([]string, 0, len(set))
	for perm := range set {
		list = append(list, perm)
	}
	slices.Sort(list)
	return set, list
}

// NormalizeServers cleans a server scope list; empty means unrestricted ("*").
func NormalizeServers(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if s == "*" {
			return []string{"*"}
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}
