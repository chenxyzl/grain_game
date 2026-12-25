<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, hasPerm, ITEM_CATALOG, sessionState, type BagItem, type CharacterDetail } from '@/api/client'

const props = defineProps<{ initialCharId?: number }>()

const charIdInput = ref(props.initialCharId ? String(props.initialCharId) : '')
const loading = ref(false)
const detail = ref<CharacterDetail | null>(null)

const grantTpl = ref(2010001)
const grantCount = ref(5)
const grantViaMail = ref(false)
const grantReason = ref('gm_grant')

const revokeTpl = ref(2010001)
const revokeCount = ref(1)
const goldDelta = ref(500)
const goldReason = ref('gm_adjust')

const equippedRows = computed(() => {
  const eq = detail.value?.inventory?.equipped || {}
  return Object.entries(eq).map(([slot, item]) => ({ slot, ...item }))
})

const bagRows = computed<BagItem[]>(() => detail.value?.inventory?.bag || [])
const containers = computed(() => detail.value?.inventory?.containers || [])

const BAG_TYPE_LABEL: Record<number, string> = { 1: '主背包', 2: '材料袋', 3: '任务袋' }
const CATEGORY_LABEL: Record<number, string> = { 1: '装备', 2: '消耗品', 3: '材料', 4: '任务', 5: '货币' }

async function loadCharacter() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请输入 Character ID')
  loading.value = true
  try {
    detail.value = await apiRequest<CharacterDetail>('GET', `/api/gm/characters/${id}`)
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    loading.value = false
  }
}

watch(
  () => props.initialCharId,
  (v) => {
    if (v) {
      charIdInput.value = String(v)
      loadCharacter()
    }
  },
  { immediate: true },
)

async function grantItem() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请先填写 Character ID')
  try {
    const res = await apiRequest<{ delivered: string }>('POST', `/api/gm/characters/${id}/items/grant`, {
      templateId: grantTpl.value,
      count: grantCount.value,
      viaMail: grantViaMail.value,
      reason: grantReason.value,
    })
    ElMessage.success(`道具已发放（途径：${res.delivered}）`)
    await loadCharacter()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function revokeByUid(uid: string) {
  const id = Number(charIdInput.value)
  if (!id) return
  try {
    await apiRequest('POST', `/api/gm/characters/${id}/items/revoke`, { itemUid: uid, reason: 'gm_revoke' })
    ElMessage.success(`已回收物品 ${uid}`)
    await loadCharacter()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function revokeByTemplate() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请先填写 Character ID')
  try {
    const res = await apiRequest<{ removed: number }>('POST', `/api/gm/characters/${id}/items/revoke`, {
      templateId: revokeTpl.value,
      count: revokeCount.value,
      reason: 'gm_revoke_batch',
    })
    ElMessage.success(`已按模板回收 ${res.removed} 件`)
    await loadCharacter()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function adjustGold() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请先填写 Character ID')
  try {
    const res = await apiRequest<{ balance?: number; approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      `/api/gm/characters/${id}/gold`,
      { delta: goldDelta.value, reason: goldReason.value },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`单次金币变更达到审批阈值，已提交审批单 ${res.ticket?.id} 等待复核`)
    } else {
      ElMessage.success(`金币调整成功，当前余额：${res.balance}`)
      await loadCharacter()
    }
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title"><span>角色资产查询</span></div>
    </template>
    <div style="display: flex; gap: 12px; align-items: center; flex-wrap: wrap">
      <el-input v-model="charIdInput" placeholder="输入 Character ID" style="width: 240px" @keyup.enter="loadCharacter" />
      <el-button type="primary" :loading="loading" @click="loadCharacter">加载角色背包与货币</el-button>
      <template v-if="detail">
        <el-tag type="info">角色：{{ detail.name }}</el-tag>
        <el-tag :type="detail.online ? 'success' : 'info'">{{ detail.online ? '在线' : '离线' }}</el-tag>
        <el-tag type="warning">金币：{{ detail.gold ?? 0 }}</el-tag>
        <el-tag>未读邮件：{{ detail.mailUnread ?? 0 }} / 待领附件：{{ detail.mailUnclaimed ?? 0 }}</el-tag>
      </template>
    </div>
  </el-card>

  <el-row v-if="hasPerm('player:asset_grant')" :gutter="16">
    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header><div class="section-title">发放道具</div></template>
        <el-form label-width="90px" size="small">
          <el-form-item label="道具模板">
            <el-select v-model="grantTpl" style="width: 100%">
              <el-option v-for="item in ITEM_CATALOG" :key="item.templateId" :label="`${item.templateId} - ${item.name}`" :value="item.templateId" />
            </el-select>
          </el-form-item>
          <el-form-item label="发放数量">
            <el-input-number v-model="grantCount" :min="1" :max="999" />
          </el-form-item>
          <el-form-item label="发放原因">
            <el-input v-model="grantReason" />
          </el-form-item>
          <el-form-item label="走邮件附件">
            <el-switch v-model="grantViaMail" active-text="发邮件(背包满自动转邮件)" />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" @click="grantItem">确认发放道具</el-button>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>

    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header>
          <div class="section-title">
            <span>金币调整 &amp; 按模板回收</span>
            <el-tag size="small" type="warning">≥ {{ sessionState.approvalGoldThreshold }} 需审批</el-tag>
          </div>
        </template>
        <el-form label-width="90px" size="small">
          <el-form-item label="金币增减">
            <el-input-number v-model="goldDelta" :step="100" />
            <el-input v-model="goldReason" placeholder="原因" style="width: 140px; margin-left: 8px" />
            <el-button type="warning" style="margin-left: 8px" @click="adjustGold">应用</el-button>
          </el-form-item>
          <el-divider />
          <el-form-item label="回收模板">
            <el-select v-model="revokeTpl" style="width: 100%">
              <el-option v-for="item in ITEM_CATALOG" :key="item.templateId" :label="`${item.templateId} - ${item.name}`" :value="item.templateId" />
            </el-select>
          </el-form-item>
          <el-form-item label="回收数量">
            <el-input-number v-model="revokeCount" :min="1" :max="999" />
            <el-button type="danger" style="margin-left: 8px" @click="revokeByTemplate">按模板回收</el-button>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>
  </el-row>

  <el-row :gutter="16">
    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header>
          <div class="section-title">
            <span>背包物品 ({{ bagRows.length }})</span>
            <div style="display: flex; gap: 6px">
              <el-tag v-for="c in containers" :key="c.bagType" size="small" type="info">
                {{ BAG_TYPE_LABEL[c.bagType] || `包#${c.bagType}` }}: {{ c.used }}/{{ c.capacity }}
              </el-tag>
            </div>
          </div>
        </template>
        <el-table :data="bagRows" size="small" border stripe empty-text="暂无背包数据">
          <el-table-column prop="uid" label="Item UID" min-width="155" />
          <el-table-column prop="templateId" label="模板" width="70" />
          <el-table-column label="分包/分类" width="115">
            <template #default="{ row }">
              <span>{{ BAG_TYPE_LABEL[row.bagType || 1] || '-' }} / {{ CATEGORY_LABEL[row.category || 0] || '-' }}</span>
            </template>
          </el-table-column>
          <el-table-column prop="count" label="数量" width="60" />
          <el-table-column label="状态" width="90">
            <template #default="{ row }">
              <el-tag v-if="row.bound" size="small" type="warning">绑</el-tag>
              <el-tag v-if="row.locked" size="small" type="danger" style="margin-left: 2px">锁</el-tag>
              <span v-if="!row.bound && !row.locked">-</span>
            </template>
          </el-table-column>
          <el-table-column v-if="hasPerm('player:asset_grant')" label="操作" width="75">
            <template #default="{ row }">
              <el-button type="danger" link size="small" @click="revokeByUid(row.uid)">回收</el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-card>
    </el-col>

    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header><div class="section-title">已穿戴装备 ({{ equippedRows.length }})</div></template>
        <el-table :data="equippedRows" size="small" border stripe empty-text="暂无已穿戴装备">
          <el-table-column prop="slot" label="槽位" width="90" />
          <el-table-column prop="uid" label="Item UID" min-width="150" />
          <el-table-column prop="templateId" label="模板 ID" width="90" />
          <el-table-column v-if="hasPerm('player:asset_grant')" label="操作" width="85">
            <template #default="{ row }">
              <el-button type="danger" link size="small" @click="revokeByUid(row.uid)">回收</el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-card>
    </el-col>
  </el-row>
</template>
