<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, hasPerm } from '@/api/client'

interface HotScriptStatus {
  loaded: boolean
  version: string
  sha256: string
  loadedAtUnix?: number
}

interface CurrencyReport {
  currency: string
  playerAndEscrow: number
  systemFaucetNet: number
  systemSinkTotal: number
  expectedNet: number
  discrepancy: number
  balanced: boolean
}

interface ReconcileReport {
  auditedAt: string
  txCount: number
  pendingOutbox: number
  deadLetterOutbox: number
  balanced: boolean
  currencies: Record<string, CurrencyReport>
}

interface AntiCheatAlert {
  time: string
  serverId?: string
  charId?: number
  event: string
  detail?: string
  extra?: {
    violation?: string
    score?: number
    scoreDelta?: number
    action?: number
    replay?: string
  }
}

const activeTab = ref('hotscript')

// --- HotScript 规则热更沙箱 ---
const hsLoading = ref(false)
const hsStatus = ref<HotScriptStatus>({ loaded: false, version: '', sha256: '' })
const hsTarget = ref('all')
const hsReason = ref('ops_hot_rule_update')
const hsBundleJson = ref(
  JSON.stringify(
    {
      version: 'event-2026-v1',
      rules: [
        {
          id: 'weekend_double_drop',
          hook: 'monster_drop',
          enabled: true,
          when: { op: 'gte', field: 'level', intVal: 1 },
          actions: [{ kind: 'reward_multiplier_bp', value: 15000 }],
        },
      ],
    },
    null,
    2,
  ),
)

async function loadHotScriptStatus() {
  try {
    hsStatus.value = await apiRequest<HotScriptStatus>('GET', '/api/ops/hotscript/status')
  } catch (e: any) {
    ElMessage.error(e.message || '加载规则版本失败')
  }
}

async function reloadHotScript() {
  hsLoading.value = true
  try {
    const res = await apiRequest<{ version: string; sha256: string }>('POST', '/api/ops/hotscript/reload', {
      target: hsTarget.value,
      bundleJson: hsBundleJson.value,
      reason: hsReason.value,
    })
    ElMessage.success(`规则沙箱热更成功：version=${res.version}`)
    await loadHotScriptStatus()
  } catch (e: any) {
    ElMessage.error(e.message || '规则校验或热更失败')
  } finally {
    hsLoading.value = false
  }
}

// --- Economy 复式账本对账 ---
const econLoading = ref(false)
const reconcileReport = ref<ReconcileReport | null>(null)
const currencyRows = ref<CurrencyReport[]>([])

async function runReconcile() {
  econLoading.value = true
  try {
    const rep = await apiRequest<ReconcileReport>('GET', '/api/ops/economy/reconcile')
    reconcileReport.value = rep
    currencyRows.value = Object.values(rep.currencies || {})
    ElMessage.success(rep.balanced ? '全服复式账本零误差平衡' : '检测到账本偏差，请立即核查！')
  } catch (e: any) {
    ElMessage.error(e.message || '对账执行失败')
  } finally {
    econLoading.value = false
  }
}

// --- AntiCheat 反作弊告警与回放 ---
const acLoading = ref(false)
const acCharFilter = ref('')
const alerts = ref<AntiCheatAlert[]>([])
const replayDialog = ref(false)
const replayContent = ref('')

async function loadAlerts() {
  acLoading.value = true
  try {
    const q = acCharFilter.value.trim() ? `?charId=${encodeURIComponent(acCharFilter.value.trim())}&limit=50` : '?limit=50'
    const res = await apiRequest<{ alerts: AntiCheatAlert[] }>('GET', `/api/ops/anticheat/alerts${q}`)
    alerts.value = res.alerts || []
  } catch (e: any) {
    ElMessage.error(e.message || '加载反作弊告警失败')
  } finally {
    acLoading.value = false
  }
}

function viewReplay(row: AntiCheatAlert) {
  const raw = row.extra?.replay || '[]'
  try {
    replayContent.value = JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    replayContent.value = raw
  }
  replayDialog.value = true
}

function actionLabel(act?: number) {
  switch (act) {
    case 3:
      return '强制踢线 (Kick)'
    case 2:
      return '限速告警 (Throttle)'
    case 1:
      return '审计记录 (AuditLog)'
    default:
      return '正常'
  }
}

onMounted(() => {
  if (hasPerm('ops:cluster_read')) {
    void loadHotScriptStatus()
  }
  if (hasPerm('audit:read')) {
    void loadAlerts()
  }
})
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>高级治理（E05 规则沙箱 · 复式账本对账 · E06 反作弊风控）</span>
      </div>
    </template>

    <el-tabs v-model="activeTab">
      <el-tab-pane label="HotScript 规则热更沙箱" name="hotscript">
        <el-descriptions :column="3" border size="small" style="margin-bottom: 16px">
          <el-descriptions-item label="运行态">
            <el-tag :type="hsStatus.loaded ? 'success' : 'info'" size="small">
              {{ hsStatus.loaded ? '已加载' : '未加载规则包' }}
            </el-tag>
          </el-descriptions-item>
          <el-descriptions-item label="当前版本">{{ hsStatus.version || '-' }}</el-descriptions-item>
          <el-descriptions-item label="SHA-256">{{ hsStatus.sha256 ? hsStatus.sha256.slice(0, 16) + '...' : '-' }}</el-descriptions-item>
        </el-descriptions>

        <el-form label-width="110px">
          <el-form-item label="广播目标">
            <el-select v-model="hsTarget" style="width: 220px">
              <el-option label="全集群 (all)" value="all" />
              <el-option label="仅 Game" value="game" />
              <el-option label="仅 World" value="world" />
            </el-select>
          </el-form-item>
          <el-form-item label="变更说明">
            <el-input v-model="hsReason" placeholder="例如：周末双倍掉落热更" style="max-width: 460px" />
          </el-form-item>
          <el-form-item label="规则 JSON">
            <el-input v-model="hsBundleJson" type="textarea" :rows="12" style="font-family: monospace" />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" :loading="hsLoading" :disabled="!hasPerm('ops:runtime_config')" @click="reloadHotScript">
              校验并全集群热更
            </el-button>
            <el-button @click="loadHotScriptStatus">刷新状态</el-button>
          </el-form-item>
        </el-form>
      </el-tab-pane>

      <el-tab-pane label="Economy 复式账本与对账" name="economy">
        <div style="margin-bottom: 14px; display: flex; gap: 10px; align-items: center">
          <el-button type="primary" :loading="econLoading" @click="runReconcile">执行实时全局零和对账</el-button>
          <el-tag v-if="reconcileReport" :type="reconcileReport.balanced ? 'success' : 'danger'">
            {{ reconcileReport.balanced ? '全局守恒平衡 (0 误差)' : '发现账本误差！' }}
          </el-tag>
        </div>

        <el-descriptions v-if="reconcileReport" :column="4" border size="small" style="margin-bottom: 16px">
          <el-descriptions-item label="审计时间">{{ reconcileReport.auditedAt }}</el-descriptions-item>
          <el-descriptions-item label="累计流水笔数">{{ reconcileReport.txCount }}</el-descriptions-item>
          <el-descriptions-item label="待投递 Outbox">{{ reconcileReport.pendingOutbox }}</el-descriptions-item>
          <el-descriptions-item label="死信 Outbox">{{ reconcileReport.deadLetterOutbox }}</el-descriptions-item>
        </el-descriptions>

        <el-table :data="currencyRows" stripe border empty-text="点击「执行实时全局零和对账」拉取结果">
          <el-table-column prop="currency" label="币种" width="120" />
          <el-table-column prop="systemFaucetNet" label="系统总发行 (Faucet)" width="170" />
          <el-table-column prop="systemSinkTotal" label="系统总回收 (Sink)" width="170" />
          <el-table-column prop="expectedNet" label="理论流通总量" width="160" />
          <el-table-column prop="playerAndEscrow" label="玩家+托管实际总量" width="170" />
          <el-table-column prop="discrepancy" label="误差 (须为 0)" width="130" />
          <el-table-column label="状态" width="110">
            <template #default="{ row }">
              <el-tag :type="row.balanced ? 'success' : 'danger'" size="small">{{ row.balanced ? '平衡' : '异常' }}</el-tag>
            </template>
          </el-table-column>
        </el-table>
      </el-tab-pane>

      <el-tab-pane label="AntiCheat 行为风控与回放" name="anticheat">
        <div style="margin-bottom: 14px; display: flex; gap: 10px">
          <el-input v-model="acCharFilter" placeholder="按 Character ID 筛选（可选）" style="width: 240px" @keyup.enter="loadAlerts" />
          <el-button type="primary" :loading="acLoading" @click="loadAlerts">刷新告警流</el-button>
        </div>

        <el-table :data="alerts" stripe border empty-text="暂无反作弊告警事件">
          <el-table-column prop="time" label="时间" width="200" />
          <el-table-column prop="serverId" label="服标识" width="140" />
          <el-table-column prop="charId" label="角色 ID" width="180" />
          <el-table-column label="违规类型" width="200">
            <template #default="{ row }">{{ row.extra?.violation || row.detail || '-' }}</template>
          </el-table-column>
          <el-table-column label="风险分" width="100">
            <template #default="{ row }">{{ row.extra?.score ?? '-' }}</template>
          </el-table-column>
          <el-table-column label="处置动作" width="170">
            <template #default="{ row }">{{ actionLabel(row.extra?.action) }}</template>
          </el-table-column>
          <el-table-column label="确定性回放" min-width="140">
            <template #default="{ row }">
              <el-button type="primary" link @click="viewReplay(row)">查看 128 帧回放</el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-tab-pane>
    </el-tabs>
  </el-card>

  <el-dialog v-model="replayDialog" title="128 帧确定性行为回放证据流" width="680px">
    <pre style="max-height: 420px; overflow: auto; background: #0d1117; padding: 12px; border-radius: 6px; font-size: 12px">{{ replayContent }}</pre>
  </el-dialog>
</template>
