<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm } from '@/api/client'

const serverId = ref('grain_game_dev')
const serverStatus = ref<'online' | 'busy' | 'maintenance'>('online')
const serverNotice = ref('例行维护中，预计 15 分钟后开服')

const broadcastText = ref('服务器将在 5 分钟后进行维护，请提前安全下线')
const kickReason = ref('scheduled_maintenance')

const guestMode = ref<'unchanged' | 'true' | 'false'>('unchanged')
const cellCap = ref<number | undefined>(undefined)
const safeCap = ref<number | undefined>(undefined)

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
  const body: Record<string, any> = { target: 'all' }
  if (guestMode.value !== 'unchanged') body.allowGuest = guestMode.value === 'true'
  if (cellCap.value && cellCap.value > 0) body.cellCap = cellCap.value
  if (safeCap.value && safeCap.value > 0) body.safeCap = safeCap.value
  try {
    await apiRequest('POST', '/api/ops/runtime-config', body)
    ElMessage.success('运行时参数已热更新广播至集群节点')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}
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
    <template #header><div class="section-title">运行时参数免重启热调控（Grain EventStream 广播）</div></template>
    <el-form label-width="150px" size="small" style="max-width: 620px">
      <el-form-item label="Gate 游客入口开关">
        <el-select v-model="guestMode" style="width: 240px">
          <el-option label="保持不变" value="unchanged" />
          <el-option label="关闭游客入口 (false)" value="false" />
          <el-option label="开启游客入口 (true)" value="true" />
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
</template>
