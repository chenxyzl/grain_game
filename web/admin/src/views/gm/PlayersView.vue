<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm, type AccountSummary, type CharacterView } from '@/api/client'

const emit = defineEmits<{
  (e: 'manage-items', charId: number): void
  (e: 'manage-mails', charId: number): void
}>()

const usernameQuery = ref('')
const accountIdQuery = ref('')
const loading = ref(false)
const account = ref<AccountSummary | null>(null)
const characters = ref<CharacterView[]>([])

const lockDialog = ref(false)
const lockReason = ref('violation')
const lockDuration = ref(3600)

async function lookupByUsername() {
  if (!usernameQuery.value.trim()) return ElMessage.warning('请输入用户名')
  loading.value = true
  try {
    account.value = await apiRequest<AccountSummary>(
      'GET',
      `/api/gm/accounts?username=${encodeURIComponent(usernameQuery.value.trim())}`,
    )
    accountIdQuery.value = String(account.value.accountId)
    await loadCharacters(account.value.accountId)
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

async function lookupById() {
  const id = Number(accountIdQuery.value)
  if (!id) return ElMessage.warning('请输入有效的 Account ID')
  loading.value = true
  try {
    account.value = await apiRequest<AccountSummary>('GET', `/api/gm/accounts/${id}`)
    await loadCharacters(id)
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

async function loadCharacters(accId: number) {
  const res = await apiRequest<{ characters: CharacterView[] }>('GET', `/api/gm/accounts/${accId}/characters`)
  characters.value = res.characters || []
}

async function confirmLock() {
  if (!account.value) return
  try {
    await apiRequest('POST', `/api/gm/accounts/${account.value.accountId}/lock`, {
      reason: lockReason.value,
      durationSeconds: Number(lockDuration.value) || 0,
    })
    ElMessage.success('账号已锁定并触发在线踢出')
    lockDialog.value = false
    await lookupById()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function unlockAccount() {
  if (!account.value) return
  try {
    await apiRequest('POST', `/api/gm/accounts/${account.value.accountId}/unlock`, {})
    ElMessage.success('账号已解锁')
    await lookupById()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function kickAccount() {
  if (!account.value) return
  try {
    await apiRequest('POST', `/api/gm/accounts/${account.value.accountId}/kick`, { reason: 'gm_kick' })
    ElMessage.success('已撤销会话并踢下线')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function deleteCharacter(row: CharacterView) {
  try {
    const { value: reason } = await ElMessageBox.prompt(
      `确认提交角色「${row.name}」(#${row.characterId}) 注销审批？注销属高危操作，需另一名复核员审批通过后生效。`,
      '提交角色注销审批',
      { inputValue: 'player_request', confirmButtonText: '提交审批单', cancelButtonText: '取消', type: 'warning' },
    )
    const res = await apiRequest<{ approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      `/api/gm/characters/${row.characterId}/delete`,
      { reason },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`已提交角色注销审批单 ${res.ticket?.id}，请等待复核员在「高危审批中心」批准`)
    } else {
      ElMessage.success(`角色 #${row.characterId} 已注销`)
      if (account.value) await loadCharacters(account.value.accountId)
    }
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}

async function evictDiscardMemory(row: CharacterView) {
  try {
    const { value: reason } = await ElMessageBox.prompt(
      `高危应急：强制踢下线角色「${row.name}」(#${row.characterId}) 并丢弃当前 PlayerActor 内存（跳过 PreStop SaveAll，不写回 MongoDB），仅在内存态疑似损坏或乐观锁冲突时使用！`,
      '丢弃内存强驱逐（跳过存盘）',
      { inputValue: 'suspected_memory_corruption', confirmButtonText: '确认强驱逐', cancelButtonText: '取消', type: 'error' },
    )
    const res = await apiRequest<{ evicted: boolean; note?: string }>(
      'POST',
      `/api/gm/characters/${row.characterId}/evict-discard`,
      { reason },
    )
    if (res.evicted) {
      ElMessage.warning(`角色 #${row.characterId} 已踢下线并丢弃内存（未刷盘）`)
    } else {
      ElMessage.info(res.note || '角色当前未在线')
    }
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '操作失败')
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title"><span>账号检索</span></div>
    </template>
    <div style="display: flex; flex-wrap: wrap; gap: 12px">
      <el-input v-model="usernameQuery" placeholder="按用户名查询 (username)" style="width: 240px" @keyup.enter="lookupByUsername" />
      <el-button type="primary" :loading="loading" @click="lookupByUsername">按用户名查</el-button>
      <el-divider direction="vertical" />
      <el-input v-model="accountIdQuery" placeholder="按 Account ID 查询" style="width: 220px" @keyup.enter="lookupById" />
      <el-button :loading="loading" @click="lookupById">按 ID 查</el-button>
    </div>
  </el-card>

  <el-card v-if="account" class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>账号信息 #{{ account.accountId }}</span>
        <div v-if="hasPerm('player:moderate')" style="display: flex; gap: 8px">
          <el-button v-if="!account.banned" type="danger" size="small" @click="lockDialog = true">锁定 / 封禁</el-button>
          <el-button v-else type="success" size="small" @click="unlockAccount">解锁账号</el-button>
          <el-button type="warning" size="small" @click="kickAccount">强制踢下线</el-button>
        </div>
      </div>
    </template>
    <el-descriptions :column="3" border size="small">
      <el-descriptions-item label="Account ID">{{ account.accountId }}</el-descriptions-item>
      <el-descriptions-item label="用户名">{{ account.username }}</el-descriptions-item>
      <el-descriptions-item label="状态">
        <el-tag :type="account.banned ? 'danger' : 'success'">{{ account.banned ? '已锁定/封禁' : '正常' }}</el-tag>
      </el-descriptions-item>
      <el-descriptions-item label="封禁原因">{{ account.banReason || '-' }}</el-descriptions-item>
      <el-descriptions-item label="解封时间">{{ account.banUntil || (account.banned ? '永久' : '-') }}</el-descriptions-item>
      <el-descriptions-item label="Token Version">{{ account.tokenVersion }}</el-descriptions-item>
    </el-descriptions>
  </el-card>

  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>名下角色列表 ({{ characters.length }})</span>
      </div>
    </template>
    <el-table :data="characters" stripe border empty-text="请先检索账号">
      <el-table-column prop="characterId" label="Character ID" width="190" />
      <el-table-column prop="name" label="角色名" width="150" />
      <el-table-column prop="serverId" label="所属服" width="150" />
      <el-table-column label="地图 / 坐标" width="190">
        <template #default="{ row }">{{ row.mapId }} ({{ row.posX }}, {{ row.posY }})</template>
      </el-table-column>
      <el-table-column prop="gold" label="金币" width="110" />
      <el-table-column prop="saveVersion" label="存档版本" width="95" />
      <el-table-column label="操作" min-width="250">
        <template #default="{ row }">
          <el-button type="primary" link @click="emit('manage-items', row.characterId)">道具/金币</el-button>
          <el-button type="primary" link @click="emit('manage-mails', row.characterId)">邮件管理</el-button>
          <el-button v-if="hasPerm('player:moderate')" type="warning" link @click="evictDiscardMemory(row)">丢弃内存强驱逐</el-button>
          <el-button v-if="hasPerm('player:delete')" type="danger" link @click="deleteCharacter(row)">注销角色(需审批)</el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-card>

  <el-dialog v-model="lockDialog" title="锁定 / 封禁账号" width="420px">
    <el-form label-width="100px">
      <el-form-item label="封禁原因">
        <el-input v-model="lockReason" placeholder="例如：使用外挂 / 违规交易" />
      </el-form-item>
      <el-form-item label="封禁时长(秒)">
        <el-input-number v-model="lockDuration" :min="0" :step="600" style="width: 100%" />
        <div style="font-size: 12px; color: #8b949e">填 0 表示永久封禁</div>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="lockDialog = false">取消</el-button>
      <el-button type="danger" @click="confirmLock">确认锁定</el-button>
    </template>
  </el-dialog>
</template>
