<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm, sessionState, type ApprovalTicket } from '@/api/client'

const tickets = ref<ApprovalTicket[]>([])
const statusFilter = ref('')
const loading = ref(false)

async function loadTickets() {
  loading.value = true
  try {
    const q = statusFilter.value ? `?status=${encodeURIComponent(statusFilter.value)}` : ''
    const res = await apiRequest<{ tickets: ApprovalTicket[] }>('GET', `/api/admin/approvals${q}`)
    tickets.value = res.tickets || []
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadTickets)

async function approve(t: ApprovalTicket) {
  try {
    const { value } = await ElMessageBox.prompt(`确认审批通过并立即执行 [${t.summary}]？请输入复核意见：`, 'Maker-Checker 审批通过', {
      inputValue: '核验无误，批准执行',
    })
    await apiRequest('POST', `/api/admin/approvals/${t.id}/approve`, { comment: value })
    ElMessage.success(`审批单 ${t.id} 已批准并执行完成`)
    await loadTickets()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '审批失败')
  }
}

async function reject(t: ApprovalTicket) {
  try {
    const { value } = await ElMessageBox.prompt(`请输入拒绝理由（工单 ${t.id}）：`, '拒绝高危工单', {
      inputValue: '风险未评估，暂缓执行',
    })
    await apiRequest('POST', `/api/admin/approvals/${t.id}/reject`, { comment: value })
    ElMessage.success(`审批单 ${t.id} 已拒绝`)
    await loadTickets()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function cancelTicket(t: ApprovalTicket) {
  try {
    await ElMessageBox.confirm(`确认撤销您提交的审批单 ${t.id}？`, '撤销审批单', { type: 'warning' })
    await apiRequest('POST', `/api/admin/approvals/${t.id}/cancel`)
    ElMessage.success('审批单已撤销')
    await loadTickets()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

function statusTag(status: ApprovalTicket['status']) {
  switch (status) {
    case 'pending': return 'warning'
    case 'executed': return 'success'
    case 'rejected':
    case 'failed': return 'danger'
    default: return 'info'
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>高危操作审批中心（Maker-Checker 双人复核）</span>
        <div style="display: flex; gap: 8px">
          <el-select v-model="statusFilter" size="small" style="width: 140px" placeholder="全部状态" clearable @change="loadTickets">
            <el-option label="待审批 (pending)" value="pending" />
            <el-option label="已执行 (executed)" value="executed" />
            <el-option label="已拒绝 (rejected)" value="rejected" />
            <el-option label="已撤销 (cancelled)" value="cancelled" />
            <el-option label="执行失败 (failed)" value="failed" />
          </el-select>
          <el-button type="primary" size="small" :loading="loading" @click="loadTickets">刷新队列</el-button>
        </div>
      </div>
    </template>

    <el-alert
      title="四眼原则强制生效：高危操作（全服邮件、角色软注销、单次发币 ≥ 阈值、停服维护、全服清场）需由另一名拥有 admin:approval_review 权限的管理员复核通过后原子执行，禁止自审。"
      type="info"
      :closable="false"
      style="margin-bottom: 14px"
    />

    <el-table :data="tickets" size="small" border stripe empty-text="暂无审批单">
      <el-table-column prop="id" label="工单号" width="160" />
      <el-table-column label="状态" width="100">
        <template #default="{ row }">
          <el-tag size="small" :type="statusTag(row.status)">{{ row.status }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="action" label="动作" width="145" />
      <el-table-column prop="summary" label="摘要" min-width="220" show-overflow-tooltip />
      <el-table-column prop="reason" label="申请理由" width="140" show-overflow-tooltip />
      <el-table-column prop="requesterName" label="提单人 (Maker)" width="120" />
      <el-table-column prop="approverName" label="审批人 (Checker)" width="130" />
      <el-table-column label="操作" width="180">
        <template #default="{ row }">
          <template v-if="row.status === 'pending'">
            <template v-if="hasPerm('admin:approval_review') && row.requesterId !== sessionState.user?.id">
              <el-button type="success" link size="small" @click="approve(row)">通过执行</el-button>
              <el-button type="danger" link size="small" @click="reject(row)">拒绝</el-button>
            </template>
            <el-tag v-else-if="row.requesterId === sessionState.user?.id" size="small" type="info" style="margin-right: 6px">不可自审</el-tag>
            <el-button v-if="row.requesterId === sessionState.user?.id" type="warning" link size="small" @click="cancelTicket(row)">撤销</el-button>
          </template>
          <span v-else style="font-size: 12px; color: #8b949e">{{ row.error || row.reviewComment || '-' }}</span>
        </template>
      </el-table-column>
    </el-table>
  </el-card>
</template>
