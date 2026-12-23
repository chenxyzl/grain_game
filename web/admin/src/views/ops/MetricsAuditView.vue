<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, type AuditEntry } from '@/api/client'

const auditRows = ref<AuditEntry[]>([])
const metricsMap = ref<Record<string, any>>({})
const loadingAudit = ref(false)
const loadingMetrics = ref(false)

async function loadAudit() {
  loadingAudit.value = true
  try {
    const res = await apiRequest<{ entries: AuditEntry[] }>('ops', 'GET', '/api/ops/audit?limit=100')
    auditRows.value = res.entries || []
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loadingAudit.value = false
  }
}

async function loadMetrics() {
  loadingMetrics.value = true
  try {
    const res = await apiRequest<{ targets: Record<string, any> }>('ops', 'GET', '/api/ops/metrics')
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
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>GM &amp; Ops 操作审计日志</span>
        <el-button type="primary" size="small" :loading="loadingAudit" @click="loadAudit">刷新日志</el-button>
      </div>
    </template>
    <el-table :data="auditRows" size="small" border stripe max-height="360">
      <el-table-column prop="id" label="#" width="65" />
      <el-table-column prop="time" label="时间 (UTC)" width="190" />
      <el-table-column label="角色" width="80">
        <template #default="{ row }">
          <el-tag size="small" :type="row.role === 'ops' ? 'warning' : 'primary'">{{ row.role.toUpperCase() }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="operator" label="操作员" width="110" />
      <el-table-column prop="action" label="动作" width="155" />
      <el-table-column prop="target" label="目标" width="140" />
      <el-table-column prop="detail" label="详情" min-width="180" show-overflow-tooltip />
      <el-table-column label="结果" width="90">
        <template #default="{ row }">
          <el-tag size="small" :type="row.ok ? 'success' : 'danger'">{{ row.ok ? '成功' : '失败' }}</el-tag>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>节点 Prometheus 指标聚合 (GRAIN_ADMIN_METRICS_TARGETS)</span>
        <el-button size="small" :loading="loadingMetrics" @click="loadMetrics">拉取指标</el-button>
      </div>
    </template>
    <pre style="background: #090d12; border: 1px solid #30363d; border-radius: 6px; padding: 12px; max-height: 280px; overflow: auto; font-size: 12px">{{ JSON.stringify(metricsMap, null, 2) }}</pre>
  </el-card>
</template>
