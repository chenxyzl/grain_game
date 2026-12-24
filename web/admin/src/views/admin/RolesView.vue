<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, type AdminRole, type PermissionMeta } from '@/api/client'

const roles = ref<AdminRole[]>([])
const allPerms = ref<PermissionMeta[]>([])
const loading = ref(false)
const dialogVisible = ref(false)
const isEditing = ref(false)

const form = ref({
  name: '',
  description: '',
  permissions: [] as string[],
})

async function loadRoles() {
  loading.value = true
  try {
    const res = await apiRequest<{ roles: AdminRole[]; allPermissions: PermissionMeta[] }>('GET', '/api/admin/roles')
    roles.value = res.roles || []
    allPerms.value = res.allPermissions || []
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadRoles)

function openCreate() {
  isEditing.value = false
  form.value = { name: '', description: '', permissions: ['player:read'] }
  dialogVisible.value = true
}

function openEdit(r: AdminRole) {
  isEditing.value = true
  form.value = { name: r.name, description: r.description, permissions: [...r.permissions] }
  dialogVisible.value = true
}

async function saveRole() {
  try {
    const path = isEditing.value ? `/api/admin/roles/${encodeURIComponent(form.value.name)}` : '/api/admin/roles'
    const method = isEditing.value ? 'PUT' : 'POST'
    await apiRequest(method, path, form.value)
    ElMessage.success('角色权限已保存并即时生效')
    dialogVisible.value = false
    await loadRoles()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function deleteRole(r: AdminRole) {
  try {
    await ElMessageBox.confirm(`确认删除自定义角色 ${r.name}？`, '删除角色', { type: 'warning' })
    await apiRequest('DELETE', `/api/admin/roles/${encodeURIComponent(r.name)}`)
    ElMessage.success('角色已删除')
    await loadRoles()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>RBAC 角色与原子权限矩阵 ({{ roles.length }})</span>
        <div style="display: flex; gap: 8px">
          <el-button size="small" :loading="loading" @click="loadRoles">刷新</el-button>
          <el-button type="primary" size="small" @click="openCreate">新建自定义角色</el-button>
        </div>
      </div>
    </template>

    <el-table :data="roles" size="small" border stripe>
      <el-table-column prop="name" label="角色名" width="150" />
      <el-table-column label="类型" width="85">
        <template #default="{ row }">
          <el-tag size="small" :type="row.system ? 'warning' : 'success'">{{ row.system ? '内置' : '自定义' }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="description" label="说明" width="220" />
      <el-table-column label="原子权限集合" min-width="300">
        <template #default="{ row }">
          <el-tag v-for="p in row.permissions" :key="p" size="small" type="info" style="margin: 2px 4px">{{ p }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="130">
        <template #default="{ row }">
          <el-button v-if="row.name !== 'super_admin'" type="primary" link size="small" @click="openEdit(row)">编辑</el-button>
          <el-button v-if="!row.system" type="danger" link size="small" @click="deleteRole(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-dialog v-model="dialogVisible" :title="isEditing ? `编辑角色：${form.name}` : '新建自定义角色'" width="580px">
    <el-form label-width="95px" size="small">
      <el-form-item label="角色标识">
        <el-input v-model="form.name" :disabled="isEditing" placeholder="例如 cs_support" />
      </el-form-item>
      <el-form-item label="角色说明">
        <el-input v-model="form.description" placeholder="说明适用岗位职责" />
      </el-form-item>
      <el-form-item label="权限勾选">
        <el-checkbox-group v-model="form.permissions" style="display: flex; flex-direction: column; gap: 6px">
          <el-checkbox v-for="p in allPerms" :key="p.code" :value="p.code">
            <span style="font-family: monospace; color: #58a6ff">{{ p.code }}</span>
            <span style="margin-left: 8px; color: #c9d1d9">{{ p.label }}</span>
          </el-checkbox>
        </el-checkbox-group>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="dialogVisible = false">取消</el-button>
      <el-button type="primary" @click="saveRole">保存</el-button>
    </template>
  </el-dialog>
</template>
