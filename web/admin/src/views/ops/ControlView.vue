<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm } from '@/api/client'

const serverId = ref('grain_game_dev')
const serverStatus = ref<'online' | 'busy' | 'maintenance'>('online')
const serverNotice = ref('例行维护中，预计 15 分钟后开服')

const broadcastText = ref('服务器将在 5 分钟后进行维护，请提前安全下线')
const kickReason = ref('scheduled_maintenance')

const runtimeTarget = ref<'all' | 'gate' | 'game' | 'world'>('all')
const guestMode = ref<'unchanged' | 'true' | 'false'>('unchanged')
const cellCap = ref<number | undefined>(undefined)
const safeCap = ref<number | undefined>(undefined)
const logLevel = ref<'' | 'debug' | 'info' | 'warn' | 'error'>('')
const disabledRpcIdsText = ref('')
const clearDisabledRpcs = ref(false)

const tableTarget = ref<'all' | 'game' | 'world'>('game')
const tableVersion = ref('')
const tableDir = ref('')
const tableReason = ref('hotfix_table_reload')
const tableAcks = ref<any[]>([])

async function applyServerState() {
  try {
    const res = await apiRequest<{ approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      `/api/ops/servers/${encodeURIComponent(serverId.value)}/state`,
      {
        status: serverStatus.value,
        notice: serverNotice.value,
        reason: serverNotice.value,
      },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`切换区服维护模式已提交审批单 ${res.ticket?.id}，请等待复核员在「高危审批中心」批准`)
    } else {
      ElMessage.success(`区服 ${serverId.value} 状态已切换为 ${serverStatus.value}`)
    }
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function sendBroadcast() {
  if (!broadcastText.value.trim()) return ElMessage.warning('请输入广播内容')
  try {
    await apiRequest('POST', '/api/ops/broadcast', { text: broadcastText.value })
    ElMessage.success('全服系统公告已下发')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function kickAll() {
  try {
    await ElMessageBox.confirm('全服优雅清场属于高危运维操作，将提交至 Maker-Checker 审批队列由另一名复核员批准后执行，是否继续？', '提交全服清场审批', {
      type: 'warning',
      confirmButtonText: '提交审批单',
      cancelButtonText: '取消',
    })
    const res = await apiRequest<{ evicted?: number; approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      '/api/ops/kick-all',
      { reason: kickReason.value },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`已提交全服清场审批单 ${res.ticket?.id} 等待复核`)
    } else {
      ElMessage.success(`已向所有 Gate 下发清场指令（清理活跃会话：${res.evicted}）`)
    }
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function applyRuntimeConfig() {
  const body: Record<string, any> = { target: runtimeTarget.value }
  if (guestMode.value !== 'unchanged') body.allowGuest = guestMode.value === 'true'
  if (cellCap.value && cellCap.value > 0) body.cellCap = cellCap.value
  if (safeCap.value && safeCap.value > 0) body.safeCap = safeCap.value
  if (logLevel.value) body.logLevel = logLevel.value
  if (clearDisabledRpcs.value) {
    body.disabledRpcIds = []
  } else if (disabledRpcIdsText.value.trim()) {
    const ids = disabledRpcIdsText.value
      .split(/[\s,]+/)
      .map((s) => Number(s.trim()))
      .filter((n) => Number.isInteger(n) && n > 0)
    if (ids.length === 0) return ElMessage.warning('请输入合法的正整数 RPC ID（逗号分隔）')
    body.disabledRpcIds = ids
  }
  try {
    await apiRequest('POST', '/api/ops/runtime-config', body)
    ElMessage.success('运行时参数已热更新广播至集群节点')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function refreshTableVersions() {
  if (!hasPerm('ops:cluster_read')) return
  try {
    const res = await apiRequest<{ nodes: any[] }>('GET', '/api/ops/tables/versions')
    tableAcks.value = res.nodes || []
  } catch (e: any) {
    ElMessage.error(e.message || '加载配表版本 ACK 失败')
  }
}

async function reloadTables() {
  try {
    const res = await apiRequest<{ version: string; sha256: string }>('POST', '/api/ops/tables/reload', {
      target: tableTarget.value,
      version: tableVersion.value.trim(),
      tableDir: tableDir.value.trim(),
      reason: tableReason.value.trim(),
    })
    ElMessage.success(`配表热更已广播：version=${res.version} sha256=${res.sha256.slice(0, 12)}...`)
    setTimeout(refreshTableVersions, 400)
  } catch (e: any) {
    ElMessage.error(e.message || '配表热更广播失败')
  }
}

onMounted(refreshTableVersions)
</script>

<template>
  <el-row v-if="hasPerm('ops:maintenance')" :gutter="16">
    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header><div class="section-title">区服维护开关与公告（切换维护需审批）</div></template>
        <el-form label-width="95px" size="small">
          <el-form-item label="Server ID">
            <el-input v-model="serverId" />
          </el-form-item>
          <el-form-item label="区服状态">
            <el-radio-group v-model="serverStatus">
              <el-radio-button value="online">正常开服</el-radio-button>
              <el-radio-button value="busy">繁忙</el-radio-button>
              <el-radio-button value="maintenance">维护中（需审批）</el-radio-button>
            </el-radio-group>
          </el-form-item>
          <el-form-item label="维护公告">
            <el-input v-model="serverNotice" />
          </el-form-item>
          <el-form-item>
            <el-button type="warning" @click="applyServerState">应用区服状态</el-button>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>

    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header><div class="section-title">全服广播 &amp; 维护清场</div></template>
        <el-form label-width="95px" size="small">
          <el-form-item label="公告内容">
            <el-input v-model="broadcastText" type="textarea" :rows="2" />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" @click="sendBroadcast">发送全服系统广播</el-button>
          </el-form-item>
          <el-divider />
          <el-form-item label="清场原因">
            <el-input v-model="kickReason" />
          </el-form-item>
          <el-form-item>
            <el-button type="danger" @click="kickAll">提交全服清场审批</el-button>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>
  </el-row>

  <el-card v-if="hasPerm('ops:runtime_config')" class="page-card" shadow="never">
    <template #header><div class="section-title">运行时参数、RPC 秒级熔断与动态日志级别热调控</div></template>
    <el-form label-width="175px" size="small" style="max-width: 680px">
      <el-form-item label="目标服务 Target">
        <el-select v-model="runtimeTarget" style="width: 240px">
          <el-option label="全集群 (all)" value="all" />
          <el-option label="Gate 网关 (gate)" value="gate" />
          <el-option label="Game 逻辑服 (game)" value="game" />
          <el-option label="World 空间服 (world)" value="world" />
        </el-select>
      </el-form-item>
      <el-form-item label="Gate 游客入口开关">
        <el-select v-model="guestMode" style="width: 240px">
          <el-option label="保持不变" value="unchanged" />
          <el-option label="关闭游客入口 (false)" value="false" />
          <el-option label="开启游客入口 (true)" value="true" />
        </el-select>
      </el-form-item>
      <el-form-item label="Gate 单接口热熔断 RPC IDs">
        <div style="display: flex; flex-direction: column; gap: 6px; width: 100%">
          <el-input v-model="disabledRpcIdsText" :disabled="clearDisabledRpcs" placeholder="逗号分隔如 10703,11402（命中立即返回 503）" />
          <el-checkbox v-model="clearDisabledRpcs">清空全部熔断（恢复全部 RPC）</el-checkbox>
        </div>
      </el-form-item>
      <el-form-item label="动态日志级别 (免重启)">
        <el-select v-model="logLevel" style="width: 240px">
          <el-option label="保持不变" value="" />
          <el-option label="debug（排障详细日志）" value="debug" />
          <el-option label="info（生产默认）" value="info" />
          <el-option label="warn" value="warn" />
          <el-option label="error" value="error" />
        </el-select>
      </el-form-item>
      <el-form-item label="World 战斗格上限 cellCap">
        <el-input-number v-model="cellCap" :min="1" :max="5000" placeholder="留空不修改" />
      </el-form-item>
      <el-form-item label="World 安全格上限 safeCap">
        <el-input-number v-model="safeCap" :min="1" :max="10000" placeholder="留空不修改" />
      </el-form-item>
      <el-form-item>
        <el-button type="primary" @click="applyRuntimeConfig">下发运行时热更新</el-button>
      </el-form-item>
    </el-form>
  </el-card>

  <el-card v-if="hasPerm('ops:runtime_config') || hasPerm('ops:cluster_read')" class="page-card" shadow="never">
    <template #header>
      <div style="display: flex; align-items: center; justify-content: space-between">
        <div class="section-title">集群配表 SHA-256 校验热更与节点版本 ACK</div>
        <el-button size="small" @click="refreshTableVersions">刷新节点 ACK</el-button>
      </div>
    </template>
    <el-form v-if="hasPerm('ops:runtime_config')" :inline="true" size="small" style="margin-bottom: 12px">
      <el-form-item label="Target">
        <el-select v-model="tableTarget" style="width: 120px">
          <el-option label="game" value="game" />
          <el-option label="world" value="world" />
          <el-option label="all" value="all" />
        </el-select>
      </el-form-item>
      <el-form-item label="版本号"><el-input v-model="tableVersion" placeholder="留空取 SHA 短码" style="width: 150px" /></el-form-item>
      <el-form-item label="目录"><el-input v-model="tableDir" placeholder="留空用默认 table/" style="width: 160px" /></el-form-item>
      <el-form-item label="原因"><el-input v-model="tableReason" style="width: 160px" /></el-form-item>
      <el-form-item>
        <el-button type="warning" @click="reloadTables">校验并热更全集群配表</el-button>
      </el-form-item>
    </el-form>
    <el-table :data="tableAcks" size="small" border empty-text="暂无节点上报配表版本 ACK">
      <el-table-column prop="key" label="节点 Key" min-width="140" />
      <el-table-column label="角色" width="90"><template #default="{ row }">{{ row.ack?.role }}</template></el-table-column>
      <el-table-column label="当前版本" width="130"><template #default="{ row }"><el-tag size="small" type="success">{{ row.ack?.version }}</el-tag></template></el-table-column>
      <el-table-column label="SHA-256" min-width="180"><template #default="{ row }">{{ row.ack?.sha256 }}</template></el-table-column>
      <el-table-column label="表数量" width="80"><template #default="{ row }">{{ row.ack?.fileCount }}</template></el-table-column>
      <el-table-column label="最近异常" min-width="180">
        <template #default="{ row }">
          <span v-if="row.ack?.lastError" style="color: #f85149">{{ row.ack.lastError }}</span>
          <span v-else style="color: #3fb950">正常</span>
        </template>
      </el-table-column>
    </el-table>
  </el-card>
</template>
