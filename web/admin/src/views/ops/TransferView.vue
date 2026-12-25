<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm, type TransferApplication } from '@/api/client'

const canApply = computed(() => hasPerm('transfer:apply'))
const canReview = computed(() => hasPerm('transfer:review'))
const canMerge = computed(() => hasPerm('ops:maintenance'))

const activeTab = ref(canReview.value ? 'review' : canApply.value ? 'apply' : 'merge')
const loading = ref(false)
const applications = ref<TransferApplication[]>([])
const selectedIds = ref<string[]>([])

const filters = reactive({
  status: 'pending',
  sourceServerId: '',
  targetServerId: '',
  orderId: '',
})

const applyForm = reactive({
  accountId: 0,
  characterId: 0,
  characterName: '',
  sourceServerId: 's2',
  targetServerId: 's1',
  channel: 'cs_portal',
  paymentStatus: 'free' as 'free' | 'unpaid' | 'paid',
  orderId: '',
  feeCents: 0,
  currency: 'CNY',
  note: '',
})

const manualTransferForm = reactive({
  characterId: 0,
  targetServerId: 's1',
  mode: 'soft_merge' as 'soft_merge' | 'self_service',
  reason: '',
})

const mergeForm = reactive({
  sourceServerId: 's2',
  targetServerId: 's1',
  ratePerSec: 50,
  reason: '',
})

const statusTagType: Record<string, 'info' | 'warning' | 'success' | 'danger' | 'primary'> = {
  pending: 'warning',
  executing: 'primary',
  completed: 'success',
  failed: 'danger',
  rejected: 'info',
  canceled: 'info',
}

const paymentTagType: Record<string, 'info' | 'warning' | 'success' | 'danger'> = {
  free: 'info',
  unpaid: 'warning',
  paid: 'success',
  refunded: 'danger',
}

async function fetchApplications() {
  if (!canApply.value && !canReview.value) return
  loading.value = true
  try {
    const params = new URLSearchParams()
    if (filters.status) params.set('status', filters.status)
    if (filters.sourceServerId.trim()) params.set('sourceServerId', filters.sourceServerId.trim())
    if (filters.targetServerId.trim()) params.set('targetServerId', filters.targetServerId.trim())
    if (filters.orderId.trim()) params.set('orderId', filters.orderId.trim())
    const q = params.toString() ? `?${params.toString()}` : ''
    const res = await apiRequest<{ applications: TransferApplication[] }>('GET', `/api/transfer/applications${q}`)
    applications.value = res.applications || []
  } catch (e: any) {
    ElMessage.error(e.message || '加载转服申请失败')
  } finally {
    loading.value = false
  }
}

async function onSubmitApplication() {
  if (!applyForm.characterId || !applyForm.sourceServerId.trim() || !applyForm.targetServerId.trim()) {
    ElMessage.warning('请填写角色 ID、源服与目标主服')
    return
  }
  try {
    await apiRequest('POST', '/api/transfer/applications', {
      accountId: Number(applyForm.accountId) || 0,
      characterId: Number(applyForm.characterId),
      characterName: applyForm.characterName.trim(),
      sourceServerId: applyForm.sourceServerId.trim(),
      targetServerId: applyForm.targetServerId.trim(),
      channel: applyForm.channel,
      paymentStatus: applyForm.paymentStatus,
      orderId: applyForm.orderId.trim(),
      feeCents: Number(applyForm.feeCents) || 0,
      currency: applyForm.currency.trim(),
      note: applyForm.note.trim(),
    })
    ElMessage.success('转服申请已提交，进入后台审批队列')
    applyForm.orderId = ''
    applyForm.note = ''
    await fetchApplications()
  } catch (e: any) {
    ElMessage.error(e.message || '提交转服申请失败')
  }
}

async function onCancelApp(row: TransferApplication) {
  try {
    const { value } = await ElMessageBox.prompt('撤回原因（可选）', `撤回申请 ${row.id}`, {
      confirmButtonText: '确认撤回',
      cancelButtonText: '取消',
    })
    await apiRequest('POST', `/api/transfer/applications/${row.id}/cancel`, { reason: value || '' })
    ElMessage.success('已撤回转服申请')
    await fetchApplications()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '撤回失败')
  }
}

async function onApproveApp(row: TransferApplication) {
  try {
    const { value } = await ElMessageBox.prompt(
      `确认同意并执行角色 ${row.characterId} (${row.sourceServerId} → ${row.targetServerId}) 转服？`,
      row.status === 'failed' ? '重试执行转服' : '审批通过并执行',
      { confirmButtonText: '同意执行', cancelButtonText: '取消', inputPlaceholder: '审批备注' },
    )
    await apiRequest('POST', `/api/ops/transfer/applications/${row.id}/approve`, { comment: value || '' })
    ElMessage.success(`申请 ${row.id} 转服已完成`)
    await fetchApplications()
  } catch (e: any) {
    if (e !== 'cancel') {
      ElMessage.error(e.message || '执行转服失败')
      await fetchApplications()
    }
  }
}

async function onRejectApp(row: TransferApplication) {
  try {
    const { value } = await ElMessageBox.prompt(
      '驳回原因（若为付费订单，客服可据此原路退款）',
      `驳回申请 ${row.id}`,
      { confirmButtonText: '确认驳回', cancelButtonText: '取消', inputPlaceholder: '驳回原因' },
    )
    await apiRequest('POST', `/api/ops/transfer/applications/${row.id}/reject`, { comment: value || '' })
    ElMessage.success(`申请 ${row.id} 已驳回`)
    await fetchApplications()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '驳回失败')
  }
}

async function onBatchApprove() {
  if (selectedIds.value.length === 0) {
    ElMessage.warning('请先勾选需要批量同意的待审申请')
    return
  }
  try {
    const { value } = await ElMessageBox.prompt(
      `确认批量同意并执行已勾选的 ${selectedIds.value.length} 条转服申请？`,
      '批量审批转服',
      { confirmButtonText: '批量执行', cancelButtonText: '取消', inputPlaceholder: '批次审批备注' },
    )
    const res = await apiRequest<{ total: number; succeeded: number; failed: number }>(
      'POST',
      '/api/ops/transfer/applications/batch-approve',
      { applicationIds: selectedIds.value, comment: value || '' },
    )
    ElMessage.success(`批量审批完成：总计 ${res.total}，成功 ${res.succeeded}，失败 ${res.failed}`)
    selectedIds.value = []
    await fetchApplications()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '批量审批失败')
  }
}

async function onSubmitManualTransfer() {
  if (!manualTransferForm.characterId || !manualTransferForm.targetServerId.trim()) {
    ElMessage.warning('请填写角色 ID 与目标主服')
    return
  }
  try {
    const res = await apiRequest<{ approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      '/api/ops/transfer/character',
      {
        characterId: Number(manualTransferForm.characterId),
        targetServerId: manualTransferForm.targetServerId.trim(),
        mode: manualTransferForm.mode,
        reason: manualTransferForm.reason.trim(),
      },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`内部手动转服已提交双人审批单 ${res.ticket?.id || ''}，请由另一名复核员在审批中心通过后执行`)
    } else {
      ElMessage.success('内部手动转服已提交')
    }
    manualTransferForm.reason = ''
  } catch (e: any) {
    ElMessage.error(e.message || '提交内部手动转服失败')
  }
}

async function onSubmitSoftMerge() {
  if (!mergeForm.sourceServerId.trim() || !mergeForm.targetServerId.trim()) {
    ElMessage.warning('请填写源服与目标主服')
    return
  }
  try {
    const res = await apiRequest<{ approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      '/api/ops/transfer/soft-merge',
      {
        sourceServerId: mergeForm.sourceServerId.trim(),
        targetServerId: mergeForm.targetServerId.trim(),
        ratePerSec: Number(mergeForm.ratePerSec) || 50,
        reason: mergeForm.reason.trim(),
      },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`软合服已提交双人审批单 ${res.ticket?.id || ''}，请由另一名复核员在审批中心通过后执行`)
    } else {
      ElMessage.success('软合服任务已提交')
    }
  } catch (e: any) {
    ElMessage.error(e.message || '提交软合服失败')
  }
}

function onSelectionChange(rows: TransferApplication[]) {
  selectedIds.value = rows.filter((r) => r.status === 'pending' || r.status === 'failed').map((r) => r.id)
}

onMounted(fetchApplications)
</script>

<template>
  <el-card shadow="never">
    <template #header>
      <div style="display: flex; justify-content: space-between; align-items: center">
        <span style="font-weight: 600">角色转服中心（客服提单 · 后台审批/批量执行 · 内部手动转服与软合服）</span>
        <el-button size="small" @click="fetchApplications">刷新队列</el-button>
      </div>
    </template>

    <el-tabs v-model="activeTab">
      <el-tab-pane v-if="canApply" label="客服/代玩家转服申请" name="apply">
        <el-form :model="applyForm" label-width="110px" style="max-width: 680px">
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="角色 ID" required>
                <el-input-number v-model="applyForm.characterId" :min="1" style="width: 100%" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="账号 ID">
                <el-input-number v-model="applyForm.accountId" :min="0" style="width: 100%" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="源区服" required>
                <el-input v-model="applyForm.sourceServerId" placeholder="如 s2" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="目标主服" required>
                <el-input v-model="applyForm.targetServerId" placeholder="如 s1" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="支付状态">
                <el-select v-model="applyForm.paymentStatus" style="width: 100%">
                  <el-option label="免费 / 券 (free)" value="free" />
                  <el-option label="已支付 (paid)" value="paid" />
                  <el-option label="待支付 (unpaid)" value="unpaid" />
                </el-select>
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="支付订单号">
                <el-input v-model="applyForm.orderId" placeholder="付费转服必填，防重复提单" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="费用（分）">
                <el-input-number v-model="applyForm.feeCents" :min="0" style="width: 100%" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="角色名">
                <el-input v-model="applyForm.characterName" placeholder="便于审批核对" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="客服备注">
            <el-input v-model="applyForm.note" type="textarea" :rows="2" placeholder="玩家诉求 / 核验说明" />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" @click="onSubmitApplication">提交转服申请</el-button>
          </el-form-item>
        </el-form>
      </el-tab-pane>

      <el-tab-pane v-if="canReview || canApply" label="转服审批与批量执行" name="review">
        <div style="display: flex; gap: 10px; flex-wrap: wrap; margin-bottom: 14px; align-items: center">
          <el-select v-model="filters.status" placeholder="状态" clearable style="width: 140px" @change="fetchApplications">
            <el-option label="待审批 (pending)" value="pending" />
            <el-option label="执行中 (executing)" value="executing" />
            <el-option label="已完成 (completed)" value="completed" />
            <el-option label="失败 (failed)" value="failed" />
            <el-option label="已驳回 (rejected)" value="rejected" />
            <el-option label="已撤回 (canceled)" value="canceled" />
          </el-select>
          <el-input v-model="filters.sourceServerId" placeholder="源服" clearable style="width: 120px" />
          <el-input v-model="filters.targetServerId" placeholder="目标服" clearable style="width: 120px" />
          <el-input v-model="filters.orderId" placeholder="订单号" clearable style="width: 180px" />
          <el-button @click="fetchApplications">查询</el-button>
          <el-button v-if="canReview" type="success" :disabled="selectedIds.length === 0" @click="onBatchApprove">
            批量同意执行 ({{ selectedIds.length }})
          </el-button>
        </div>

        <el-table v-loading="loading" :data="applications" border stripe @selection-change="onSelectionChange">
          <el-table-column v-if="canReview" type="selection" width="46" />
          <el-table-column prop="id" label="申请单号" width="170" />
          <el-table-column label="角色" width="160">
            <template #default="{ row }">
              <div>{{ row.characterId }}</div>
              <div v-if="row.characterName" style="font-size: 12px; color: #8b949e">{{ row.characterName }}</div>
            </template>
          </el-table-column>
          <el-table-column label="迁服方向" width="130">
            <template #default="{ row }">{{ row.sourceServerId }} → {{ row.targetServerId }}</template>
          </el-table-column>
          <el-table-column label="支付/订单" width="170">
            <template #default="{ row }">
              <el-tag size="small" :type="paymentTagType[row.paymentStatus] || 'info'">{{ row.paymentStatus }}</el-tag>
              <span v-if="row.feeCents" style="margin-left: 6px; font-size: 12px">{{ (row.feeCents / 100).toFixed(2) }} {{ row.currency || 'CNY' }}</span>
              <div v-if="row.orderId" style="font-size: 12px; color: #8b949e">{{ row.orderId }}</div>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="120">
            <template #default="{ row }">
              <el-tag size="small" :type="statusTagType[row.status] || 'info'">{{ row.status }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column prop="applicantName" label="提单人" width="110" />
          <el-table-column prop="reviewerName" label="审批人" width="110" />
          <el-table-column label="结果 / 备注" min-width="200">
            <template #default="{ row }">
              <div v-if="row.error" style="color: #f85149">{{ row.error }}</div>
              <div v-else-if="row.transferId" style="color: #3fb950">txf: {{ row.transferId }}</div>
              <div v-if="row.reviewComment || row.note" style="font-size: 12px; color: #8b949e">
                {{ row.reviewComment || row.note }}
              </div>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="210" fixed="right">
            <template #default="{ row }">
              <el-button
                v-if="canReview && (row.status === 'pending' || row.status === 'failed')"
                size="small"
                type="success"
                @click="onApproveApp(row)"
              >
                {{ row.status === 'failed' ? '重试' : '同意' }}
              </el-button>
              <el-button v-if="canReview && row.status === 'pending'" size="small" type="danger" plain @click="onRejectApp(row)">
                驳回
              </el-button>
              <el-button v-if="canApply && row.status === 'pending'" size="small" plain @click="onCancelApp(row)">
                撤回
              </el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-tab-pane>

      <el-tab-pane v-if="canMerge" label="内部手动转服与软合服" name="merge">
        <el-row :gutter="20">
          <el-col :xs="24" :lg="12">
            <el-card shadow="never" style="margin-bottom: 16px">
              <template #header><span style="font-weight: 600">内部手动单角色转服（免玩家提单）</span></template>
              <el-alert
                type="info"
                show-icon
                :closable="false"
                style="margin-bottom: 14px"
                title="供内部运营/客服直接为指定角色发起转服，走统一高危审批中心双人复核（Maker-Checker）。选择官方强制模式可绕过 7 天冷却与周结算窗口。"
              />
              <el-form :model="manualTransferForm" label-width="100px">
                <el-form-item label="角色 ID" required>
                  <el-input-number v-model="manualTransferForm.characterId" :min="1" style="width: 100%" />
                </el-form-item>
                <el-form-item label="目标主服" required>
                  <el-input v-model="manualTransferForm.targetServerId" placeholder="如 s1" />
                </el-form-item>
                <el-form-item label="执行模式">
                  <el-select v-model="manualTransferForm.mode" style="width: 100%">
                    <el-option label="官方强制模式（绕过冷却/自动撤单）" value="soft_merge" />
                    <el-option label="玩家标准模式（校验冷却/零托管）" value="self_service" />
                  </el-select>
                </el-form-item>
                <el-form-item label="操作原因" required>
                  <el-input v-model="manualTransferForm.reason" type="textarea" :rows="2" placeholder="例如：VIP 异常修复 / 内部测试迁服" />
                </el-form-item>
                <el-form-item>
                  <el-button type="primary" @click="onSubmitManualTransfer">提交手动转服双人审批</el-button>
                </el-form-item>
              </el-form>
            </el-card>
          </el-col>

          <el-col :xs="24" :lg="12">
            <el-card shadow="never" style="margin-bottom: 16px">
              <template #header><span style="font-weight: 600">官方批量软合服（整服迁入主服）</span></template>
              <el-alert
                type="warning"
                show-icon
                :closable="false"
                style="margin-bottom: 14px"
                title="官方软合服强制走 Maker-Checker 双人审批：通过后自动先将源服切换为 maintenance 维护态、冻结源服交易行并批量驱动统一转服状态机。"
              />
              <el-form :model="mergeForm" label-width="100px">
                <el-form-item label="被合源服" required>
                  <el-input v-model="mergeForm.sourceServerId" placeholder="如 s2" />
                </el-form-item>
                <el-form-item label="目标主服" required>
                  <el-input v-model="mergeForm.targetServerId" placeholder="如 s1" />
                </el-form-item>
                <el-form-item label="迁移速率(/s)">
                  <el-input-number v-model="mergeForm.ratePerSec" :min="1" :max="500" style="width: 100%" />
                </el-form-item>
                <el-form-item label="合服说明" required>
                  <el-input v-model="mergeForm.reason" type="textarea" :rows="2" placeholder="例如：S2 低活跃软合入 S1" />
                </el-form-item>
                <el-form-item>
                  <el-button type="danger" @click="onSubmitSoftMerge">提交软合服双人审批</el-button>
                </el-form-item>
              </el-form>
            </el-card>
          </el-col>
        </el-row>
      </el-tab-pane>
    </el-tabs>
  </el-card>
</template>
