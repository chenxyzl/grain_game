import { reactive } from 'vue'

export type ConsoleRole = 'gm' | 'ops'

export const authState = reactive({
  operator: sessionStorage.getItem('grain_operator') || 'admin',
  gmToken: sessionStorage.getItem('grain_gm_token') || '',
  opsToken: sessionStorage.getItem('grain_ops_token') || '',
})

export function saveAuthState() {
  sessionStorage.setItem('grain_operator', authState.operator)
  sessionStorage.setItem('grain_gm_token', authState.gmToken)
  sessionStorage.setItem('grain_ops_token', authState.opsToken)
}

export async function apiRequest<T = any>(
  role: ConsoleRole,
  method: 'GET' | 'POST' | 'DELETE',
  path: string,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = {
    'X-Operator': authState.operator || 'admin',
  }
  if (role === 'gm') {
    headers['X-GM-Token'] = authState.gmToken
  } else {
    headers['X-Ops-Token'] = authState.opsToken
  }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  const resp = await fetch(path, {
    method,
    headers,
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
    const msg = typeof parsed === 'object' && parsed?.error ? parsed.error : `HTTP ${resp.status}`
    throw new Error(msg)
  }
  return parsed as T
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
  }
}

export interface AuditEntry {
  id: number
  time: string
  role: string
  operator: string
  action: string
  target: string
  detail?: string
  ok: boolean
  error?: string
}

export const ITEM_CATALOG = [
  { templateId: 101, name: 'Iron Sword (铁剑 / 武器)' },
  { templateId: 102, name: 'Frontier Greatsword (边境大剑 / 武器)' },
  { templateId: 201, name: 'Scout Armor (侦察护甲 / 防具)' },
  { templateId: 301, name: 'Ranger Boots (游侠战靴 / 鞋子)' },
  { templateId: 501, name: 'Wolf Pelt (狼皮 / 材料)' },
  { templateId: 601, name: 'Health Potion (生命药水 / 消耗品)' },
]
