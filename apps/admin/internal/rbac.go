package internal

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// 原子级 RBAC 权限码（采用 resource:action 命名规范，所有接口按需校验）。
const (
	PermPlayerRead          = "player:read"           // 查询玩家账号与角色信息
	PermPlayerModerate      = "player:moderate"       // 封禁、解封与踢玩家下线
	PermPlayerAssetGrant    = "player:asset_grant"    // 发放/回收道具及调整金币
	PermPlayerDelete        = "player:delete"         // 角色软注销（高危，强制双人审批）
	PermMailSendDirect      = "mail:send_direct"      // 发送定向邮件及删除单封邮件
	PermMailSendBroadcast   = "mail:send_broadcast"   // 全服广播邮件（高危，强制双人审批）
	PermOpsClusterRead      = "ops:cluster_read"      // 查看集群拓扑、Gate 端点与监控指标
	PermOpsMaintenance      = "ops:maintenance"       // 区服维护开关、全服公告与维护清场
	PermOpsRuntimeConfig    = "ops:runtime_config"    // 运行时参数免重启热调控
	PermTransferApply       = "transfer:apply"        // 客服页面/外部付费门户提交与查询转服申请
	PermTransferReview      = "transfer:review"       // 后台审核转服申请（单条同意/驳回与批量同意执行）
	PermAuditRead           = "audit:read"            // 查询实名操作审计日志
	PermAdminUserManage     = "admin:user_manage"     // 管理后台实名员工账号
	PermAdminRoleManage     = "admin:role_manage"     // 管理 RBAC 角色与权限矩阵
	PermAdminApprovalReview = "admin:approval_review" // 审批中心高危工单复核（Checker）
	PermAdminAPIKeyManage   = "admin:apikey_manage"   // 签发与吊销机器 Scoped API Key
)

// 内置系统角色标识（服务启动时幂等写入，system=true 不可删除）。
const (
	RoleSuperAdmin  = "super_admin"
	RoleViewer      = "viewer"
	RoleGMJunior    = "gm_junior"
	RoleGMSenior    = "gm_senior"
	RoleOpsOperator = "ops_operator"
	RoleApprover    = "approver"
)

// PermissionMeta 描述原子权限的分组与中文展示名，供前端权限矩阵渲染与后端校验使用。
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
	{Code: PermTransferApply, Group: "gm", Label: "客服页面/门户提交与查询玩家转服申请"},
	{Code: PermTransferReview, Group: "ops", Label: "后台审核转服申请（单条/批量审批执行）"},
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

// SanitizePermissions 对权限码列表做去重、去空白与白名单合法性校验。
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

// AdminRole 表示持久化在 MongoDB 中的 RBAC 角色及其原子权限集合。
type AdminRole struct {
	Name        string    `bson:"_id" json:"name"`
	Description string    `bson:"description" json:"description"`
	Permissions []string  `bson:"permissions" json:"permissions"`
	System      bool      `bson:"system" json:"system"`
	CreatedAt   time.Time `bson:"createdAt" json:"createdAt"`
	UpdatedAt   time.Time `bson:"updatedAt" json:"updatedAt"`
}

// BuiltInRoles 返回 6 个开箱即用的系统内置角色，在冷启动时幂等写入 admin_roles 集合。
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
			Description: "初级 GM/客服：玩家查询、封禁/解封、踢下线与提交玩家转服申请",
			Permissions: []string{PermPlayerRead, PermPlayerModerate, PermTransferApply},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleGMSenior,
			Description: "高级 GM：完整玩家管理、资产发放、邮件、客服转服提单与高危提单权限",
			Permissions: []string{
				PermPlayerRead, PermPlayerModerate, PermPlayerAssetGrant,
				PermPlayerDelete, PermMailSendDirect, PermMailSendBroadcast, PermTransferApply, PermAuditRead,
			},
			System:    true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			Name:        RoleOpsOperator,
			Description: "游戏运维（Ops）：集群总览、维护开关、全服广播清场、热调控与转服审批执行",
			Permissions: []string{PermOpsClusterRead, PermOpsMaintenance, PermOpsRuntimeConfig, PermTransferReview, PermAuditRead},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        RoleApprover,
			Description: "安全复核员（Checker）：只读巡检、高危操作审批中心复核与转服审批",
			Permissions: []string{PermPlayerRead, PermOpsClusterRead, PermAuditRead, PermAdminApprovalReview, PermTransferReview},
			System:      true,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}
}

// AdminUser 表示后台实名员工账号（存入 MongoDB admin_users）。
// 密码哈希与 TOTP 密钥均标记 json:"-"，确保任何 API 响应都不会泄露敏感凭据；
// PermVersion 在修改角色、禁用、改密或重置 MFA 时递增，用于秒级失效该账号所有在线会话。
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

// AdminAPIKey 表示面向自动化脚本/CI 的受限机器密钥（数据库仅存 SHA-256 哈希，明文只在签发时返回一次）。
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

// ApprovalStatus 标识高危操作 Maker-Checker 审批工单的生命周期状态。
type ApprovalStatus string

const (
	ApprovalPending   ApprovalStatus = "pending"   // 待复核
	ApprovalApproved  ApprovalStatus = "approved"  // 已抢占审批权，执行中
	ApprovalRejected  ApprovalStatus = "rejected"  // 复核拒绝
	ApprovalCancelled ApprovalStatus = "cancelled" // 提单人主动撤销
	ApprovalExecuted  ApprovalStatus = "executed"  // 已批准且执行成功
	ApprovalFailed    ApprovalStatus = "failed"    // 已批准但下游执行失败
)

// ApprovalTicket 持久化高危操作的参数快照、申请理由、双人审批记录与执行结果。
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

// AdminSession 为存入 Redis 的人类管理员有状态会话，支持滑动续期与按账号批量吊销。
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

// Principal 表示当前请求通过鉴权后的调用主体（人类员工或机器 API Key），绑定在请求 Context 中。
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

// CanAccessServer 校验调用主体是否有权操作指定区服。
// AllowedServers 为空或包含 "*" 表示拥有全服操作权限，否则必须精确命中目标区服。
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

// ResolvePermissions 根据用户绑定的多个角色实时合并并排序去重后的原子权限集合。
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
