<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiRequest, hasPerm } from '@/api/client'

interface MeshCell {
  cell_id?: string
  cellId?: string
  world_id?: string
  worldId?: string
  scene_id?: string
  sceneId?: string
  min_x?: number
  minX?: number
  min_y?: number
  minY?: number
  max_x?: number
  maxX?: number
  max_y?: number
  maxY?: number
  slot_id?: string
  slotId?: string
  cell_epoch?: number
  cellEpoch?: number
  state?: string
  parent_id?: string
  parentId?: string
  entity_count?: number
  entityCount?: number
}

interface MeshTopology {
  world_id?: string
  worldId?: string
  topology_epoch?: number
  topologyEpoch?: number
  combat_slot_id?: string
  combatSlotId?: string
  combat_epoch?: number
  combatEpoch?: number
  cells?: MeshCell[]
  active_slots?: string[]
  activeSlots?: string[]
  draining_slots?: string[]
  drainingSlots?: string[]
}

interface CityEntry {
  city_id?: string
  cityId?: string
  population?: number
  capacity?: number
  load_level?: string
  loadLevel?: string
  overflow_state?: string
  overflowState?: string
  close_at_unix?: number
  closeAtUnix?: number
}

interface CityStatusResp {
  world_id?: string
  worldId?: string
  version?: number
  entries?: CityEntry[]
}

const worldId = ref('grain_game_dev')
const loading = ref(false)
const topology = ref<MeshTopology | null>(null)
const cityStatus = ref<CityStatusResp | null>(null)

const drainFromSlot = ref('')
const drainToSlot = ref('')
const drainReason = ref('zero_downtime_world_upgrade')

const splitCellId = ref('root')
const splitTargetSlot = ref('')
const splitAxis = ref<'' | 'x' | 'y'>('')
const splitCoord = ref<number>(0)
const splitReason = ref('hotspot_split')

const mergeCellA = ref('root_a')
const mergeCellB = ref('root_b')
const mergeTargetSlot = ref('')
const mergeReason = ref('hotspot_cooled_merge')

function activeSlotsOf(t: MeshTopology | null): string[] {
  return t?.active_slots || t?.activeSlots || []
}
function drainingSlotsOf(t: MeshTopology | null): string[] {
  return t?.draining_slots || t?.drainingSlots || []
}
function cellsOf(t: MeshTopology | null): MeshCell[] {
  return t?.cells || []
}
function cellIdOf(c: MeshCell): string {
  return c.cell_id || c.cellId || ''
}
function slotIdOf(c: MeshCell): string {
  return c.slot_id || c.slotId || ''
}
function loadTagType(lv: string): 'success' | 'warning' | 'danger' | 'info' {
  if (lv === 'full') return 'danger'
  if (lv === 'crowded' || lv === 'busy') return 'warning'
  if (lv === 'idle') return 'success'
  return 'info'
}

async function refreshAll() {
  loading.value = true
  try {
    const q = `?worldId=${encodeURIComponent(worldId.value.trim())}`
    const [topo, cities] = await Promise.all([
      apiRequest<MeshTopology>('GET', `/api/ops/mesh/topology${q}`),
      apiRequest<CityStatusResp>('GET', `/api/ops/cities/status${q}`),
    ])
    topology.value = topo
    cityStatus.value = cities
    const slots = activeSlotsOf(topo)
    if (!drainFromSlot.value && slots.length > 0) drainFromSlot.value = slots[0]
    if (!drainToSlot.value && slots.length > 1) drainToSlot.value = slots[1]
    const cells = cellsOf(topo)
    if (cells.length > 0 && !cells.some((c) => cellIdOf(c) === splitCellId.value)) {
      splitCellId.value = cellIdOf(cells[0])
    }
  } catch (e: any) {
    ElMessage.error(e.message || '加载网格拓扑与主城状态失败')
  } finally {
    loading.value = false
  }
}

async function triggerDrainSlot() {
  if (!drainFromSlot.value.trim()) return ElMessage.warning('请输入要排空的源槽位 fromSlotId')
  try {
    await ElMessageBox.confirm(
      `确认将 World 槽位 "${drainFromSlot.value}" 上的全部 Region 与 CombatActor 无损热移交至 "${drainToSlot.value || '自动选择健康槽位'}"？完成后可对老 World 进程发送 SIGTERM 实现零停服升级。`,
      'World 零停服排空热移交',
      { type: 'warning', confirmButtonText: '立即热移交', cancelButtonText: '取消' },
    )
    const res = await apiRequest<any>('POST', '/api/ops/mesh/drain', {
      worldId: worldId.value.trim(),
      fromSlotId: drainFromSlot.value.trim(),
      toSlotId: drainToSlot.value.trim(),
      reason: drainReason.value.trim(),
    })
    ElMessage.success(
      `热移交成功！迁移网格数=${res.migrated_cells ?? res.migratedCells ?? 0}，Combat迁移=${res.combat_migrated ?? res.combatMigrated ?? false}`,
    )
    await refreshAll()
  } catch (e: any) {
    if (e !== 'cancel') ElMessage.error(e.message || '排空热移交失败')
  }
}

async function triggerSplitCell() {
  if (!splitCellId.value.trim()) return ElMessage.warning('请输入要分裂的 cellId')
  try {
    await apiRequest('POST', '/api/ops/mesh/split', {
      worldId: worldId.value.trim(),
      cellId: splitCellId.value.trim(),
      targetSlotId: splitTargetSlot.value.trim(),
      axis: splitAxis.value,
      splitCoord: splitCoord.value,
      reason: splitReason.value.trim(),
    })
    ElMessage.success(`网格 ${splitCellId.value} 动态 BSP 分裂成功`)
    await refreshAll()
  } catch (e: any) {
    ElMessage.error(e.message || '分裂失败')
  }
}

async function triggerMergeCells() {
  if (!mergeCellA.value.trim() || !mergeCellB.value.trim()) return ElMessage.warning('请输入相邻两个网格 ID')
  try {
    await apiRequest('POST', '/api/ops/mesh/merge', {
      worldId: worldId.value.trim(),
      cellAId: mergeCellA.value.trim(),
      cellBId: mergeCellB.value.trim(),
      targetSlotId: mergeTargetSlot.value.trim(),
      reason: mergeReason.value.trim(),
    })
    ElMessage.success(`网格 ${mergeCellA.value} + ${mergeCellB.value} 合并成功`)
    await refreshAll()
  } catch (e: any) {
    ElMessage.error(e.message || '合并失败')
  }
}

onMounted(refreshAll)
</script>

<template>
  <div>
    <el-card class="page-card" shadow="never">
      <template #header>
        <div style="display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap">
          <div class="section-title">Dynamic Server Meshing 动态网格与 World 零停服热替换</div>
          <div style="display: flex; align-items: center; gap: 8px">
            <el-input v-model="worldId" size="small" style="width: 220px" placeholder="World ID (如 grain_game_dev)" />
            <el-button size="small" type="primary" :loading="loading" @click="refreshAll">刷新拓扑与主城</el-button>
          </div>
        </div>
      </template>

      <el-descriptions :column="4" border size="small" style="margin-bottom: 16px">
        <el-descriptions-item label="World ID">{{ topology?.world_id || topology?.worldId || worldId }}</el-descriptions-item>
        <el-descriptions-item label="Topology Epoch">{{ topology?.topology_epoch ?? topology?.topologyEpoch ?? 0 }}</el-descriptions-item>
        <el-descriptions-item label="Combat 宿主槽位">
          <el-tag size="small" type="success">{{ topology?.combat_slot_id || topology?.combatSlotId || '未启用 meshSlot' }}</el-tag>
          <span style="margin-left: 6px; color: #8b949e">Epoch {{ topology?.combat_epoch ?? topology?.combatEpoch ?? 0 }}</span>
        </el-descriptions-item>
        <el-descriptions-item label="活跃 / 排空中槽位">
          <el-tag v-for="s in activeSlotsOf(topology)" :key="s" size="small" type="primary" style="margin-right: 4px">{{ s }}</el-tag>
          <el-tag v-for="s in drainingSlotsOf(topology)" :key="'d-' + s" size="small" type="warning" style="margin-right: 4px">{{ s }} (draining)</el-tag>
          <span v-if="activeSlotsOf(topology).length === 0 && drainingSlotsOf(topology).length === 0" style="color: #8b949e">无已注册 meshSlot</span>
        </el-descriptions-item>
      </el-descriptions>

      <el-table :data="cellsOf(topology)" size="small" border empty-text="当前为静态东西区模式或尚未启动带 GRAIN_WORLD_MESH_SLOT 的 World 节点">
        <el-table-column label="Cell ID" min-width="120">
          <template #default="{ row }">{{ cellIdOf(row) }}</template>
        </el-table-column>
        <el-table-column label="宿主槽位 SlotID" min-width="130">
          <template #default="{ row }"><el-tag size="small" type="success">{{ slotIdOf(row) }}</el-tag></template>
        </el-table-column>
        <el-table-column label="空间范围 [MinX, MaxX) × [MinY, MaxY)" min-width="240">
          <template #default="{ row }">
            [{{ row.min_x ?? row.minX ?? 0 }}, {{ row.max_x ?? row.maxX ?? 0 }}) × [{{ row.min_y ?? row.minY ?? 0 }}, {{ row.max_y ?? row.maxY ?? 0 }})
          </template>
        </el-table-column>
        <el-table-column label="Cell Epoch" width="100">
          <template #default="{ row }">{{ row.cell_epoch ?? row.cellEpoch ?? 0 }}</template>
        </el-table-column>
        <el-table-column label="状态" width="110">
          <template #default="{ row }"><el-tag size="small">{{ row.state || 'active' }}</el-tag></template>
        </el-table-column>
      </el-table>
    </el-card>

    <el-row v-if="hasPerm('ops:runtime_config')" :gutter="16">
      <el-col :xs="24" :md="8">
        <el-card class="page-card" shadow="never">
          <template #header><div class="section-title">一键排空热移交（World 零停服升级）</div></template>
          <el-form label-width="92px" size="small">
            <el-form-item label="老槽位 From"><el-input v-model="drainFromSlot" placeholder="如 slot-v1" /></el-form-item>
            <el-form-item label="新槽位 To"><el-input v-model="drainToSlot" placeholder="留空自动选健康槽位" /></el-form-item>
            <el-form-item label="操作原因"><el-input v-model="drainReason" /></el-form-item>
            <el-form-item>
              <el-button type="warning" @click="triggerDrainSlot">排空并热移交 Region + Combat</el-button>
            </el-form-item>
          </el-form>
        </el-card>
      </el-col>

      <el-col :xs="24" :md="8">
        <el-card class="page-card" shadow="never">
          <template #header><div class="section-title">热点网格动态 BSP 分裂</div></template>
          <el-form label-width="92px" size="small">
            <el-form-item label="源 Cell ID"><el-input v-model="splitCellId" placeholder="如 root" /></el-form-item>
            <el-form-item label="子块目标槽位"><el-input v-model="splitTargetSlot" placeholder="留空自动分配" /></el-form-item>
            <el-form-item label="切分轴">
              <el-select v-model="splitAxis" style="width: 100%">
                <el-option label="自动选择最长边" value="" />
                <el-option label="按 X 轴切分" value="x" />
                <el-option label="按 Y 轴切分" value="y" />
              </el-select>
            </el-form-item>
            <el-form-item label="切分坐标">
              <el-input-number v-model="splitCoord" :step="3200" style="width: 100%" />
            </el-form-item>
            <el-form-item>
              <el-button type="primary" @click="triggerSplitCell">执行无损分裂</el-button>
            </el-form-item>
          </el-form>
        </el-card>
      </el-col>

      <el-col :xs="24" :md="8">
        <el-card class="page-card" shadow="never">
          <template #header><div class="section-title">相邻网格无损合并</div></template>
          <el-form label-width="92px" size="small">
            <el-form-item label="Cell A"><el-input v-model="mergeCellA" placeholder="如 root_a" /></el-form-item>
            <el-form-item label="Cell B"><el-input v-model="mergeCellB" placeholder="如 root_b" /></el-form-item>
            <el-form-item label="合并目标槽位"><el-input v-model="mergeTargetSlot" placeholder="留空留在 A 槽位" /></el-form-item>
            <el-form-item label="操作原因"><el-input v-model="mergeReason" /></el-form-item>
            <el-form-item>
              <el-button type="success" @click="triggerMergeCells">执行无损合并</el-button>
            </el-form-item>
          </el-form>
        </el-card>
      </el-col>
    </el-row>

    <el-card class="page-card" shadow="never">
      <template #header>
        <div class="section-title">无位面多主城实时负载 &amp; 卫星城镇溢出疏导状态（85% 激活 / 70% 滞回关闭）</div>
      </template>
      <el-table :data="cityStatus?.entries || []" size="small" border empty-text="暂无主城负载记录">
        <el-table-column label="主城 ID" min-width="130">
          <template #default="{ row }">{{ row.city_id || row.cityId }}</template>
        </el-table-column>
        <el-table-column label="人数 / 容量" width="140">
          <template #default="{ row }">{{ row.population ?? 0 }} / {{ row.capacity ?? 0 }}</template>
        </el-table-column>
        <el-table-column label="负载等级" width="120">
          <template #default="{ row }">
            <el-tag size="small" :type="loadTagType(row.load_level || row.loadLevel || 'idle')">
              {{ row.load_level || row.loadLevel || 'idle' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="卫星城镇溢出态" width="160">
          <template #default="{ row }">
            <el-tag
              size="small"
              :type="(row.overflow_state || row.overflowState) === 'active' ? 'danger' : (row.overflow_state || row.overflowState) === 'closing' ? 'warning' : 'info'"
            >
              {{ row.overflow_state || row.overflowState || 'idle' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="收摊截止时间 (Unix)" min-width="180">
          <template #default="{ row }">
            {{ (row.close_at_unix || row.closeAtUnix) ? new Date((row.close_at_unix || row.closeAtUnix) * 1000).toLocaleString() : '-' }}
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>
