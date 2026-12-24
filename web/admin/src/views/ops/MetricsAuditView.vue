<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, hasPerm, type AuditEntry } from '@/api/client'

const auditRows = ref<AuditEntry[]>([])
const metricsMap = ref<Record<string, any>>({})
const loadingAudit = ref(false)
const loadingMetrics = ref(false)

const filterRole = ref('')
const filterOperator = ref('')
const filterAction = ref('')

async function loadAudit() {
  if (!hasPerm('audit:read')) return
  loadingAudit.value = true
  try {
    const params = new URLSearchParams({ limit: '100' })
    if (filterRole.value) params.set('role', filterRole.value)
    if (filterOperator.value.trim()) params.set('operator', filterOperator.value.trim())
    if (filterAction.value.trim()) params.set('action', filterAction.value.trim())
    const res = await apiRequest<{ entries: AuditEntry[] }>('GET', `/api/audit?${params.toString()}`)
    auditRows.value = res.entries || []
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loadingAudit.value = false
  }
}

async function loadMetrics() {
  if (!hasPerm('ops:cluster_read')) return
  loadingMetrics.value = true
  try {
    const res = await apiRequest<{ targets: Record<string, any> }>('GET', '/api/ops/metrics')
    metricsMap.value = res.targets || {}
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loadingMetrics.value = false
  }
}

onMounted(() => {
  loadAudit()
  loadMetrics()
})
</script>

<template>
  <el-card v-if="hasPerm('audit:read')" class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>全链路实名操作审计日志（不可篡改 JSONL）</span>
        <div style="display: flex; gap: 8px; flex-wrap: wrap">
          <el-select v-model="filterRole" size="small" clearable placeholder="域筛选" style="width: 110px">
            <el-option label="GM" value="gm" />
            <el-option label="Ops" value="ops" />
            <el-option label="Admin" value="admin" />
            <el-option label="Auth" value="auth" />
          </el-select>
          <el-input v-model="filterOperator" size="small" placeholder="操作人" style="width: 130px" clearable />
          <el-input v-model="filterAction" size="small" placeholder="动作名" style="width: 140px" clearable />
          <el-button type="primary" size="small" :loading="loadingAudit" @click="loadAudit">查询审计</el-button>
        </div>
      </div>
    </template>
    <el-table :data="auditRows" size="small" border stripe max-height="420">
      <el-table-column prop="id" label="#" width="60" />
      <el-table-column prop="time" label="时间 (UTC)" width="185" />
      <el-table-column label="域 / 主体" width="125">
        <template #default="{ row }">
          <el-tag size="small" :type="row.role === 'ops' ? 'warning' : row.role === 'admin' ? 'danger' : 'primary'">
            {{ (row.role || '-').toUpperCase() }}
          </el-tag>
          <el-tag v-if="row.operatorType" size="small" type="info" style="margin-left: 4px">{{ row.operatorType }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="operator" label="操作人" width="120" />
      <el-table-column prop="approver" label="复核人" width="110" />
      <el-table-column prop="action" label="动作" width="160" />
      <el-table-column prop="target" label="目标" width="130" />
      <el-table-column prop="detail" label="详情" min-width="180" show-overflow-tooltip />
      <el-table-column prop="approvalId" label="审批单号" width="145" show-overflow-tooltip />
      <el-table-column prop="remoteIp" label="来源 IP" width="120" />
      <el-table-column label="结果" width="80">
        <template #default="{ row }">
          <el-tag size="small" :type="row.ok ? 'success' : 'danger'">{{ row.ok ? '成功' : '失败' }}</el-tag>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-card v-if="hasPerm('ops:cluster_read')" class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>节点 Prometheus 指标聚合 (GRAIN_ADMIN_METRICS_TARGETS)</span>
        <el-button size="small" :loading="loadingMetrics" @click="loadMetrics">拉取指标</el-button>
      </div>
    </template>
    <pre style="background: #090d12; border: 1px solid #30363d; border-radius: 6px; padding: 12px; max-height: 280px; overflow: auto; font-size: 12px">{{ JSON.stringify(metricsMap, null, 2) }}</pre>
  </el-card>
</template>
