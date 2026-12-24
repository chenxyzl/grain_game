<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, sessionState, type AdminAPIKey } from '@/api/client'

const keys = ref<AdminAPIKey[]>([])
const loading = ref(false)
const createVisible = ref(false)
const plaintextDialog = ref(false)
const issuedPlaintext = ref('')

const form = ref({
  name: '',
  scopes: ['ops:cluster_read'] as string[],
  serversText: '*',
  expiresInDays: 30,
})

async function loadKeys() {
  loading.value = true
  try {
    const res = await apiRequest<{ apiKeys: AdminAPIKey[] }>('GET', '/api/admin/api-keys')
    keys.value = res.apiKeys || []
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadKeys)

async function createKey() {
  try {
    const res = await apiRequest<{ apiKey: AdminAPIKey; plaintextKey: string }>('POST', '/api/admin/api-keys', {
      name: form.value.name,
      scopes: form.value.scopes,
      allowedServers: form.value.serversText.split(',').map((s) => s.trim()).filter(Boolean),
      expiresInDays: form.value.expiresInDays,
    })
    createVisible.value = false
    issuedPlaintext.value = res.plaintextKey
    plaintextDialog.value = true
    form.value = { name: '', scopes: ['ops:cluster_read'], serversText: '*', expiresInDays: 30 }
    await loadKeys()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function revokeKey(k: AdminAPIKey) {
  try {
    await ElMessageBox.confirm(`确认立即吊销机器 API Key "${k.name}" (${k.keyPrefix}...)？`, '吊销 API Key', { type: 'warning' })
    await apiRequest('DELETE', `/api/admin/api-keys/${k.id}`)
    ElMessage.success('API Key 已吊销')
    await loadKeys()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function copyKey() {
  try {
    await navigator.clipboard.writeText(issuedPlaintext.value)
    ElMessage.success('已复制到剪贴板')
  } catch {
    ElMessage.info('请手动选中并复制')
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>Scoped M2M API Keys（供 CI / 自动化运维脚本使用）</span>
        <div style="display: flex; gap: 8px">
          <el-button size="small" :loading="loading" @click="loadKeys">刷新</el-button>
          <el-button type="primary" size="small" @click="createVisible = true">签发 API Key</el-button>
        </div>
      </div>
    </template>

    <el-table :data="keys" size="small" border stripe empty-text="暂无 API Key">
      <el-table-column prop="name" label="服务名称" width="160" />
      <el-table-column prop="keyPrefix" label="前缀" width="130" />
      <el-table-column label="权限 Scopes" min-width="240">
        <template #default="{ row }">
          <el-tag v-for="s in row.scopes" :key="s" size="small" type="info" style="margin: 2px 4px">{{ s }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="区服范围" width="130">
        <template #default="{ row }">{{ (row.allowedServers || ['*']).join(', ') }}</template>
      </el-table-column>
      <el-table-column prop="createdBy" label="签发人" width="110" />
      <el-table-column label="状态" width="90">
        <template #default="{ row }">
          <el-tag size="small" :type="row.revoked ? 'danger' : 'success'">{{ row.revoked ? '已吊销' : '生效中' }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="90">
        <template #default="{ row }">
          <el-button v-if="!row.revoked" type="danger" link size="small" @click="revokeKey(row)">吊销</el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-dialog v-model="createVisible" title="签发最小权限 API Key" width="560px">
    <el-form label-width="110px" size="small">
      <el-form-item label="服务名称"><el-input v-model="form.name" placeholder="例如 ci-smoke-check" /></el-form-item>
      <el-form-item label="有效期（天）"><el-input-number v-model="form.expiresInDays" :min="0" :max="365" /> <span style="margin-left: 8px; color: #8b949e">0 表示永不过期</span></el-form-item>
      <el-form-item label="允许区服"><el-input v-model="form.serversText" placeholder="* 或逗号分隔区服" /></el-form-item>
      <el-form-item label="权限 Scopes">
        <el-checkbox-group v-model="form.scopes" style="display: flex; flex-direction: column; gap: 6px">
          <el-checkbox v-for="p in sessionState.allPermissions" :key="p.code" :value="p.code">
            <span style="font-family: monospace; color: #58a6ff">{{ p.code }}</span>
            <span style="margin-left: 8px">{{ p.label }}</span>
          </el-checkbox>
        </el-checkbox-group>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="createVisible = false">取消</el-button>
      <el-button type="primary" @click="createKey">签发</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="plaintextDialog" title="API Key 已签发（明文仅展示一次）" width="520px">
    <el-alert title="服务端仅存储 SHA-256 哈希，关闭弹窗后无法再次查看明文，请立即保存。调用时放入 Authorization: Bearer <key>。" type="warning" :closable="false" style="margin-bottom: 12px" />
    <el-input :model-value="issuedPlaintext" readonly style="font-family: monospace" />
    <template #footer>
      <el-button @click="copyKey">复制密钥</el-button>
      <el-button type="primary" @click="plaintextDialog = false">我已妥善保存</el-button>
    </template>
  </el-dialog>
</template>
