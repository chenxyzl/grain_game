<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest } from '@/api/client'

const loading = ref(false)
const overview = ref<any>({ servers: [], nodes: [], gateEndpoints: [], online: { onlineCount: 0, sessions: [] } })

async function loadOverview() {
  loading.value = true
  try {
    overview.value = await apiRequest('GET', '/api/ops/overview')
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadOverview)
</script>

<template>
  <el-row :gutter="16" style="margin-bottom: 16px">
    <el-col :xs="12" :md="6">
      <el-card class="page-card" shadow="never">
        <el-statistic title="当前在线角色" :value="overview.online?.onlineCount ?? 0" />
      </el-card>
    </el-col>
    <el-col :xs="12" :md="6">
      <el-card class="page-card" shadow="never">
        <el-statistic title="etcd 存活节点" :value="(overview.nodes || []).length" />
      </el-card>
    </el-col>
    <el-col :xs="12" :md="6">
      <el-card class="page-card" shadow="never">
        <el-statistic title="注册多协议 Gate" :value="(overview.gateEndpoints || []).length" />
      </el-card>
    </el-col>
    <el-col :xs="12" :md="6">
      <el-card class="page-card" shadow="never">
        <el-statistic title="对外区服数" :value="(overview.servers || []).length" />
      </el-card>
    </el-col>
  </el-row>

  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>对外区服状态（Auth）</span>
        <el-button type="primary" size="small" :loading="loading" @click="loadOverview">刷新总览</el-button>
      </div>
    </template>
    <el-table :data="overview.servers || []" size="small" border stripe>
      <el-table-column prop="serverId" label="Server ID" width="180" />
      <el-table-column label="状态" width="140">
        <template #default="{ row }">
          <el-tag size="small" :type="row.status === 'maintenance' ? 'danger' : row.status === 'busy' ? 'warning' : 'success'">
            {{ row.status }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column label="支持协议" width="200">
        <template #default="{ row }">
          <el-tag v-for="t in row.transports || []" :key="t" size="small" style="margin-right: 6px">{{ t.toUpperCase() }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="notice" label="公告" />
    </el-table>
  </el-card>

  <el-card class="page-card" shadow="never">
    <template #header><div class="section-title">etcd 注册的多协议 Gate 端点</div></template>
    <el-table :data="overview.gateEndpoints || []" size="small" border stripe>
      <el-table-column label="Server ID" width="150">
        <template #default="{ row }">{{ row.endpoints?.serverId }}</template>
      </el-table-column>
      <el-table-column label="Web (WSS)" min-width="190">
        <template #default="{ row }">{{ row.endpoints?.ws || '-' }}</template>
      </el-table-column>
      <el-table-column label="PC (TCP+TLS)" min-width="180">
        <template #default="{ row }">{{ row.endpoints?.tcp || '-' }}</template>
      </el-table-column>
      <el-table-column label="Mobile (KCP)" min-width="180">
        <template #default="{ row }">{{ row.endpoints?.kcp || '-' }}</template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-card class="page-card" shadow="never">
    <template #header><div class="section-title">Grain 集群存活节点</div></template>
    <el-table :data="overview.nodes || []" size="small" border stripe>
      <el-table-column prop="nodeId" label="Node ID" width="120" />
      <el-table-column prop="addr" label="内网 gRPC 地址" width="210" />
      <el-table-column label="注册 Kinds">
        <template #default="{ row }">
          <el-tag v-for="k in row.kinds || []" :key="k" size="small" type="info" style="margin: 2px 4px">{{ k }}</el-tag>
        </template>
      </el-table-column>
    </el-table>
  </el-card>
</template>
