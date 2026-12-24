<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, type AdminRole, type AdminUser } from '@/api/client'

const users = ref<AdminUser[]>([])
const roles = ref<AdminRole[]>([])
const loading = ref(false)

const createVisible = ref(false)
const createForm = ref({
  username: '',
  displayName: '',
  password: '',
  roles: ['gm_junior'] as string[],
  serversText: '*',
  mustChangePassword: true,
})

const editVisible = ref(false)
const editTarget = ref<AdminUser | null>(null)
const editForm = ref({
  displayName: '',
  roles: [] as string[],
  serversText: '*',
  enabled: true,
})

async function loadData() {
  loading.value = true
  try {
    const [uRes, rRes] = await Promise.all([
      apiRequest<{ users: AdminUser[] }>('GET', '/api/admin/users'),
      apiRequest<{ roles: AdminRole[] }>('GET', '/api/admin/roles').catch(() => ({ roles: [] })),
    ])
    users.value = uRes.users || []
    if (rRes.roles.length > 0) roles.value = rRes.roles
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadData)

function splitServers(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
}

async function createUser() {
  try {
    await apiRequest('POST', '/api/admin/users', {
      username: createForm.value.username,
      displayName: createForm.value.displayName,
      password: createForm.value.password,
      roles: createForm.value.roles,
      allowedServers: splitServers(createForm.value.serversText),
      mustChangePassword: createForm.value.mustChangePassword,
    })
    ElMessage.success('实名管理员账号已创建')
    createVisible.value = false
    createForm.value = { username: '', displayName: '', password: '', roles: ['gm_junior'], serversText: '*', mustChangePassword: true }
    await loadData()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

function openEdit(u: AdminUser) {
  editTarget.value = u
  editForm.value = {
    displayName: u.displayName,
    roles: [...(u.roles || [])],
    serversText: (u.allowedServers || ['*']).join(','),
    enabled: u.enabled,
  }
  editVisible.value = true
}

async function saveEdit() {
  if (!editTarget.value) return
  try {
    await apiRequest('PUT', `/api/admin/users/${editTarget.value.id}`, {
      displayName: editForm.value.displayName,
      roles: editForm.value.roles,
      allowedServers: splitServers(editForm.value.serversText),
      enabled: editForm.value.enabled,
    })
    ElMessage.success('账号权限已更新（相关会话已自动刷新/吊销）')
    editVisible.value = false
    await loadData()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function resetPassword(u: AdminUser) {
  try {
    const { value } = await ElMessageBox.prompt(`为 ${u.username} 设置新的临时密码（≥10位，含3类字符）：`, '重置密码', {
      inputType: 'password',
    })
    await apiRequest('POST', `/api/admin/users/${u.id}/reset-password`, { newPassword: value })
    ElMessage.success('密码已重置并踢下线旧会话')
    await loadData()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function resetMFA(u: AdminUser) {
  try {
    await ElMessageBox.confirm(`确认清除 ${u.username} 的 TOTP 绑定并强制下线？`, '重置 MFA', { type: 'warning' })
    await apiRequest('POST', `/api/admin/users/${u.id}/reset-mfa`)
    ElMessage.success('已重置 MFA 并吊销会话')
    await loadData()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function deleteUser(u: AdminUser) {
  try {
    await ElMessageBox.confirm(`确认永久删除管理员 ${u.username}？`, '删除管理员', { type: 'warning' })
    await apiRequest('DELETE', `/api/admin/users/${u.id}`)
    ElMessage.success('管理员已删除')
    await loadData()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

const defaultRoleNames = ['super_admin', 'viewer', 'gm_junior', 'gm_senior', 'ops_operator', 'approver']
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>实名管理员账号管理 ({{ users.length }})</span>
        <div style="display: flex; gap: 8px">
          <el-button size="small" :loading="loading" @click="loadData">刷新</el-button>
          <el-button type="primary" size="small" @click="createVisible = true">新增管理员</el-button>
        </div>
      </div>
    </template>

    <el-table :data="users" size="small" border stripe>
      <el-table-column prop="username" label="用户名" width="140" />
      <el-table-column prop="displayName" label="姓名 / 备注" width="140" />
      <el-table-column label="角色" min-width="180">
        <template #default="{ row }">
          <el-tag v-for="r in row.roles" :key="r" size="small" style="margin: 2px 4px">{{ r }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="区服范围" width="140">
        <template #default="{ row }">{{ (row.allowedServers || ['*']).join(', ') }}</template>
      </el-table-column>
      <el-table-column label="安全状态" width="170">
        <template #default="{ row }">
          <el-tag size="small" :type="row.enabled ? 'success' : 'danger'">{{ row.enabled ? '启用' : '禁用' }}</el-tag>
          <el-tag size="small" :type="row.totpEnabled ? 'success' : 'info'" style="margin-left: 4px">
            {{ row.totpEnabled ? 'MFA' : '无MFA' }}
          </el-tag>
          <el-tag v-if="row.mustChangePassword" size="small" type="warning" style="margin-left: 4px">待改密</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" min-width="250">
        <template #default="{ row }">
          <el-button type="primary" link size="small" @click="openEdit(row)">编辑/启停</el-button>
          <el-button type="warning" link size="small" @click="resetPassword(row)">重置密码</el-button>
          <el-button v-if="row.totpEnabled" type="warning" link size="small" @click="resetMFA(row)">解绑MFA</el-button>
          <el-button type="danger" link size="small" @click="deleteUser(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-dialog v-model="createVisible" title="新增实名管理员" width="480px">
    <el-form label-width="110px" size="small">
      <el-form-item label="用户名"><el-input v-model="createForm.username" placeholder="例如 gm_zhangsan" /></el-form-item>
      <el-form-item label="姓名/显示名"><el-input v-model="createForm.displayName" placeholder="张三（客服/GM）" /></el-form-item>
      <el-form-item label="初始密码"><el-input v-model="createForm.password" type="password" show-password placeholder="≥10位，含3类字符" /></el-form-item>
      <el-form-item label="分配角色">
        <el-select v-model="createForm.roles" multiple style="width: 100%">
          <el-option v-for="rn in roles.length ? roles.map((r) => r.name) : defaultRoleNames" :key="rn" :label="rn" :value="rn" />
        </el-select>
      </el-form-item>
      <el-form-item label="允许区服">
        <el-input v-model="createForm.serversText" placeholder="* 表示全服，或逗号分隔如 grain_game_dev,s2" />
      </el-form-item>
      <el-form-item label="首次登录改密">
        <el-switch v-model="createForm.mustChangePassword" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="createVisible = false">取消</el-button>
      <el-button type="primary" @click="createUser">创建</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="editVisible" :title="`编辑管理员：${editTarget?.username || ''}`" width="480px">
    <el-form label-width="100px" size="small">
      <el-form-item label="姓名/显示名"><el-input v-model="editForm.displayName" /></el-form-item>
      <el-form-item label="分配角色">
        <el-select v-model="editForm.roles" multiple style="width: 100%">
          <el-option v-for="rn in roles.length ? roles.map((r) => r.name) : defaultRoleNames" :key="rn" :label="rn" :value="rn" />
        </el-select>
      </el-form-item>
      <el-form-item label="允许区服"><el-input v-model="editForm.serversText" /></el-form-item>
      <el-form-item label="账号状态"><el-switch v-model="editForm.enabled" active-text="启用" inactive-text="禁用" /></el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="editVisible = false">取消</el-button>
      <el-button type="primary" @click="saveEdit">保存</el-button>
    </template>
  </el-dialog>
</template>
