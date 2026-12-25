import { reactive } from 'vue'

export interface PermissionMeta {
  code: string
  group: string
  label: string
}

export interface Principal {
  operatorType: 'human' | 'service'
  id: string
  username: string
  displayName: string
  roles: string[]
  permissions: string[]
  allowedServers: string[]
  mustChangePassword: boolean
  totpEnabled: boolean
  requireMfa: boolean
  csrfToken?: string
}

export interface AdminUser {
  id: string
  username: string
  displayName: string
  roles: string[]
  allowedServers: string[]
  enabled: boolean
  mustChangePassword: boolean
  totpEnabled: boolean
  permVersion: number
  lastLoginAt?: string
  createdAt: string
  updatedAt: string
}

export interface AdminRole {
  name: string
  description: string
  permissions: string[]
  system: boolean
  createdAt: string
  updatedAt: string
}

export interface AdminAPIKey {
  id: string
  name: string
  keyPrefix: string
  scopes: string[]
  allowedServers: string[]
  createdBy: string
  expiresAt?: string
  revoked: boolean
  revokedAt?: string
  lastUsedAt?: string
  createdAt: string
}

export interface ApprovalTicket {
  id: string
  action: string
  domain: string
  target: string
  serverId?: string
  payload: any
  summary: string
  reason: string
  status: 'pending' | 'approved' | 'rejected' | 'cancelled' | 'executed' | 'failed'
  requesterId: string
  requesterName: string
  approverId?: string
  approverName?: string
  reviewComment?: string
  result?: any
  error?: string
  createdAt: string
  updatedAt: string
  expiresAt: string
  executedAt?: string
}

export interface AccountSummary {
  accountId: number
  username: string
  banned: boolean
  banReason?: string
  banUntil?: string
  tokenVersion: number
  createdAt: string
}

export interface CharacterView {
  characterId: number
  accountId: number
  name: string
  serverId: string
  mapId: string
  sceneId: string
  posX: number
  posY: number
  saveVersion: number
  gold: number
  deleted: boolean
}

export interface BagItem {
  uid: string
  templateId: number
  count: number
  bagType?: number
  category?: number
  subType?: number
  quality?: number
  bound?: boolean
  locked?: boolean
  expireAt?: number
  obtainTime?: number
}

export interface BagContainerInfo {
  bagType: number
  used: number
  capacity: number
  maxCapacity: number
}

export interface CharacterDetail extends CharacterView {
  online?: boolean
  connGen?: number
  sessionId?: string
  gems?: number
  mailUnread?: number
  mailUnclaimed?: number
  mailTotal?: number
  inventory?: {
    bag: BagItem[]
    equipped: Record<string, BagItem>
    containers?: BagContainerInfo[]
  }
}

export interface AuditEntry {
  id: number
  time: string
  operatorType?: string
  operatorId?: string
  operator: string
  roles?: string[]
  role: string
  action: string
  target: string
  detail?: string
  reason?: string
  approvalId?: string
  approver?: string
  remoteIp?: string
  ok: boolean
  error?: string
}

export interface TransferApplication {
  id: string
  accountId: number
  characterId: number
  characterName?: string
  sourceServerId: string
  targetServerId: string
  channel: string
  orderId?: string
  paymentStatus: 'free' | 'unpaid' | 'paid' | 'refunded'
  feeCents?: number
  currency?: string
  note?: string
  status: 'pending' | 'executing' | 'completed' | 'failed' | 'rejected' | 'canceled'
  applicantId?: string
  applicantName?: string
  reviewerId?: string
  reviewerName?: string
  reviewComment?: string
  transferId?: string
  error?: string
  createdAt: string
  updatedAt: string
  executedAt?: string
}

export class ApiError extends Error {
  status: number
  code?: string
  constructor(message: string, status: number, code?: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

export const sessionState = reactive<{
  initialized: boolean
  user: Principal | null
  csrfToken: string
  approvalGoldThreshold: number
  allPermissions: PermissionMeta[]
}>({
  initialized: false,
  user: null,
  csrfToken: '',
  approvalGoldThreshold: 10000,
  allPermissions: [],
})

export function hasPerm(perm: string): boolean {
  return Boolean(sessionState.user?.permissions?.includes(perm))
}

export function hasAnyPerm(...perms: string[]): boolean {
  return perms.some((p) => hasPerm(p))
}

export function clearSession() {
  sessionState.user = null
  sessionState.csrfToken = ''
}

export async function apiRequest<T = any>(
  method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  path: string,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = {}
  if (method !== 'GET' && sessionState.csrfToken) {
    headers['X-CSRF-Token'] = sessionState.csrfToken
  }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  const resp = await fetch(path, {
    method,
    headers,
    credentials: 'same-origin',
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const text = await resp.text()
  let parsed: any = text
  try {
    parsed = text ? JSON.parse(text) : {}
  } catch {
    // keep raw text
  }
  if (!resp.ok) {
    const code = typeof parsed === 'object' ? parsed?.code : undefined
    const msg = typeof parsed === 'object' && parsed?.error ? parsed.error : `HTTP ${resp.status}`
    if (resp.status === 401 && path !== '/api/auth/login') {
      clearSession()
    }
    throw new ApiError(msg, resp.status, code)
  }
  return parsed as T
}

export async function loadSession(): Promise<boolean> {
  try {
    const res = await apiRequest<{
      user: Principal
      approvalGoldThreshold: number
      allPermissions: PermissionMeta[]
    }>('GET', '/api/auth/me')
    sessionState.user = res.user
    sessionState.csrfToken = res.user.csrfToken || ''
    sessionState.approvalGoldThreshold = res.approvalGoldThreshold || 10000
    sessionState.allPermissions = res.allPermissions || []
    return true
  } catch {
    clearSession()
    return false
  } finally {
    sessionState.initialized = true
  }
}

export async function loginAdmin(username: string, password: string, totpCode?: string): Promise<Principal> {
  const res = await apiRequest<{
    user: Principal
    approvalGoldThreshold: number
    allPermissions: PermissionMeta[]
  }>('POST', '/api/auth/login', { username, password, totpCode: totpCode || '' })
  sessionState.user = res.user
  sessionState.csrfToken = res.user.csrfToken || ''
  sessionState.approvalGoldThreshold = res.approvalGoldThreshold || 10000
  sessionState.allPermissions = res.allPermissions || []
  sessionState.initialized = true
  return res.user
}

export async function logoutAdmin(): Promise<void> {
  try {
    await apiRequest('POST', '/api/auth/logout')
  } finally {
    clearSession()
  }
}

export const ITEM_CATALOG = [
  { templateId: 1010001, name: 'Iron Sword (铁剑 / 装备-武器)' },
  { templateId: 1010002, name: 'Frontier Greatsword (边境大剑 / 装备-武器)' },
  { templateId: 1020001, name: 'Scout Armor (侦察护甲 / 装备-防具)' },
  { templateId: 1030001, name: 'Ranger Boots (游侠战靴 / 装备-战靴)' },
  { templateId: 1040001, name: 'Guardian Ring (守护之戒 / 装备-饰品)' },
  { templateId: 2010001, name: 'Health Potion (生命药水 / 消耗-药水)' },
  { templateId: 2020001, name: 'Fury Elixir (狂怒药剂 / 消耗-药剂)' },
  { templateId: 2030001, name: 'Gold Pouch (金币袋 / 消耗-货币袋)' },
  { templateId: 2040001, name: 'Frontier Supply Chest (补给箱 / 消耗-宝箱)' },
  { templateId: 2050001, name: 'Warhorse Whistle (战马契约 / 消耗-坐骑)' },
  { templateId: 2060001, name: 'Bag Expansion Scroll (扩容卷轴 / 消耗-扩容)' },
  { templateId: 3010001, name: 'Wolf Pelt (狼皮 / 材料)' },
  { templateId: 4010001, name: 'Frontier Patrol Orders (巡逻密令 / 任务道具)' },
]
