<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { hasAnyPerm, hasPerm, loadSession, logoutAdmin, sessionState } from '@/api/client'
import LoginView from '@/views/admin/LoginView.vue'
import SecurityView from '@/views/admin/SecurityView.vue'
import UsersView from '@/views/admin/UsersView.vue'
import RolesView from '@/views/admin/RolesView.vue'
import ApprovalsView from '@/views/admin/ApprovalsView.vue'
import ApiKeysView from '@/views/admin/ApiKeysView.vue'
import PlayersView from '@/views/gm/PlayersView.vue'
import ItemsView from '@/views/gm/ItemsView.vue'
import MailsView from '@/views/gm/MailsView.vue'
import OverviewView from '@/views/ops/OverviewView.vue'
import ControlView from '@/views/ops/ControlView.vue'
import MeshCityView from '@/views/ops/MeshCityView.vue'
import TransferView from '@/views/ops/TransferView.vue'
import AdvancedGovernanceView from '@/views/ops/AdvancedGovernanceView.vue'
import MetricsAuditView from '@/views/ops/MetricsAuditView.vue'

const activeMenu = ref('gm-players')
const selectedCharId = ref<number | undefined>(undefined)

const needsOnboarding = computed(() => {
  const u = sessionState.user
  if (!u) return false
  return u.mustChangePassword || (u.requireMfa && !u.totpEnabled)
})

const canSeeGM = computed(() =>
  hasAnyPerm('player:read', 'player:moderate', 'player:asset_grant', 'player:delete', 'mail:send_direct', 'mail:send_broadcast'),
)
const canSeeOps = computed(() =>
  hasAnyPerm('ops:cluster_read', 'ops:maintenance', 'ops:runtime_config', 'transfer:apply', 'transfer:review'),
)
const canSeeGovernance = computed(() =>
  hasAnyPerm('admin:user_manage', 'admin:role_manage', 'admin:apikey_manage'),
)

function pickDefaultMenu() {
  if (hasPerm('player:read')) activeMenu.value = 'gm-players'
  else if (hasPerm('ops:cluster_read')) activeMenu.value = 'ops-overview'
  else if (hasPerm('admin:approval_review')) activeMenu.value = 'admin-approvals'
  else if (hasPerm('admin:user_manage')) activeMenu.value = 'admin-users'
  else if (hasPerm('audit:read')) activeMenu.value = 'ops-metrics'
  else activeMenu.value = 'account-security'
}

watch(
  () => sessionState.user?.id,
  (id) => {
    if (id) pickDefaultMenu()
  },
)

onMounted(async () => {
  const ok = await loadSession()
  if (ok) pickDefaultMenu()
})

function jumpToChar(charId: number, target: 'gm-items' | 'gm-mails') {
  selectedCharId.value = charId
  activeMenu.value = target
}

async function onLogout() {
  await logoutAdmin()
  ElMessage.success('已安全退出登录')
}
</script>

<template>
  <div v-if="!sessionState.initialized" style="height: 100vh; display: flex; align-items: center; justify-content: center; color: #8b949e">
    正在校验管理会话...
  </div>

  <LoginView v-else-if="!sessionState.user" @logged-in="pickDefaultMenu" />

  <div v-else-if="needsOnboarding" style="min-height: 100vh; padding: 36px 20px; max-width: 780px; margin: 0 auto">
    <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 16px">
      <div>
        <div style="font-size: 20px; font-weight: 700">GRAIN FRONTIER — 首次登录安全引导</div>
        <div style="font-size: 13px; color: #8b949e; margin-top: 4px">
          账号：{{ sessionState.user.username }}（{{ sessionState.user.roles.join(', ') }}）
        </div>
      </div>
      <el-button size="small" @click="onLogout">退出登录</el-button>
    </div>
    <SecurityView :onboarding="true" />
  </div>

  <el-container v-else style="height: 100vh">
    <el-aside width="240px" style="background: #11161d; border-right: 1px solid #30363d; overflow-y: auto">
      <div style="padding: 18px 16px; border-bottom: 1px solid #30363d">
        <div style="font-size: 17px; font-weight: 700; letter-spacing: 0.5px">GRAIN FRONTIER</div>
        <div style="font-size: 12px; color: #8b949e; margin-top: 4px">GM · Ops · 安全治理平台</div>
      </div>

      <el-menu
        :default-active="activeMenu"
        background-color="#11161d"
        text-color="#c9d1d9"
        active-text-color="#58a6ff"
        style="border-right: none"
        @select="(k: string) => (activeMenu = k)"
      >
        <el-menu-item-group v-if="canSeeGM" title="GM 玩家管理">
          <el-menu-item v-if="hasPerm('player:read')" index="gm-players">
            <el-icon><User /></el-icon><span>账号与角色管理</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('player:read', 'player:asset_grant')" index="gm-items">
            <el-icon><Box /></el-icon><span>道具与金币管理</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('player:read', 'mail:send_direct', 'mail:send_broadcast')" index="gm-mails">
            <el-icon><Message /></el-icon><span>定向与全服邮件</span>
          </el-menu-item>
        </el-menu-item-group>

        <el-menu-item-group v-if="canSeeOps" title="Ops 运维控制">
          <el-menu-item v-if="hasPerm('ops:cluster_read')" index="ops-overview">
            <el-icon><Monitor /></el-icon><span>集群与 Gate 总览</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('ops:maintenance', 'ops:runtime_config')" index="ops-control">
            <el-icon><Setting /></el-icon><span>区服维护与热调控</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('ops:cluster_read', 'ops:runtime_config')" index="ops-mesh">
            <el-icon><Grid /></el-icon><span>动态网格与主城热替换</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('transfer:apply', 'transfer:review', 'ops:maintenance')" index="ops-transfer">
            <el-icon><Switch /></el-icon><span>转服申请与合服</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('ops:cluster_read', 'ops:runtime_config', 'audit:read')" index="ops-advanced">
            <el-icon><Setting /></el-icon><span>规则热更·对账·风控</span>
          </el-menu-item>
        </el-menu-item-group>

        <el-menu-item-group title="审批与审计">
          <el-menu-item index="admin-approvals">
            <el-icon><Checked /></el-icon><span>高危审批中心</span>
          </el-menu-item>
          <el-menu-item v-if="hasAnyPerm('audit:read', 'ops:cluster_read')" index="ops-metrics">
            <el-icon><Document /></el-icon><span>实名审计与指标</span>
          </el-menu-item>
        </el-menu-item-group>

        <el-menu-item-group v-if="canSeeGovernance" title="系统治理">
          <el-menu-item v-if="hasPerm('admin:user_manage')" index="admin-users">
            <el-icon><UserFilled /></el-icon><span>管理员账号管理</span>
          </el-menu-item>
          <el-menu-item v-if="hasPerm('admin:role_manage')" index="admin-roles">
            <el-icon><Lock /></el-icon><span>RBAC 角色权限</span>
          </el-menu-item>
          <el-menu-item v-if="hasPerm('admin:apikey_manage')" index="admin-apikeys">
            <el-icon><Key /></el-icon><span>Scoped API Keys</span>
          </el-menu-item>
        </el-menu-item-group>

        <el-menu-item-group title="个人账户">
          <el-menu-item index="account-security">
            <el-icon><Unlock /></el-icon><span>个人安全与 MFA</span>
          </el-menu-item>
        </el-menu-item-group>
      </el-menu>
    </el-aside>

    <el-container>
      <el-header style="background: #161b22; border-bottom: 1px solid #30363d; display: flex; align-items: center; justify-content: space-between; padding: 0 20px">
        <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
          <span style="font-weight: 600">{{ sessionState.user.displayName || sessionState.user.username }}</span>
          <el-tag v-for="r in sessionState.user.roles" :key="r" size="small" type="primary">{{ r }}</el-tag>
          <el-tag size="small" :type="sessionState.user.totpEnabled ? 'success' : 'warning'">
            MFA {{ sessionState.user.totpEnabled ? '已启用' : '未绑定' }}
          </el-tag>
          <el-tag size="small" type="info">
            区服范围：{{ (sessionState.user.allowedServers || ['*']).join(', ') }}
          </el-tag>
        </div>

        <div style="display: flex; align-items: center; gap: 10px">
          <el-button size="small" plain @click="activeMenu = 'account-security'">安全中心</el-button>
          <el-button size="small" type="danger" plain @click="onLogout">退出登录</el-button>
        </div>
      </el-header>

      <el-main style="background: #0d1117; overflow-y: auto; padding: 20px">
        <PlayersView
          v-if="activeMenu === 'gm-players'"
          @manage-items="(id) => jumpToChar(id, 'gm-items')"
          @manage-mails="(id) => jumpToChar(id, 'gm-mails')"
        />
        <ItemsView v-else-if="activeMenu === 'gm-items'" :initial-char-id="selectedCharId" />
        <MailsView v-else-if="activeMenu === 'gm-mails'" :initial-char-id="selectedCharId" />
        <OverviewView v-else-if="activeMenu === 'ops-overview'" />
        <ControlView v-else-if="activeMenu === 'ops-control'" />
        <MeshCityView v-else-if="activeMenu === 'ops-mesh'" />
        <TransferView v-else-if="activeMenu === 'ops-transfer'" />
        <AdvancedGovernanceView v-else-if="activeMenu === 'ops-advanced'" />
        <MetricsAuditView v-else-if="activeMenu === 'ops-metrics'" />
        <ApprovalsView v-else-if="activeMenu === 'admin-approvals'" />
        <UsersView v-else-if="activeMenu === 'admin-users'" />
        <RolesView v-else-if="activeMenu === 'admin-roles'" />
        <ApiKeysView v-else-if="activeMenu === 'admin-apikeys'" />
        <SecurityView v-else-if="activeMenu === 'account-security'" :onboarding="false" />
      </el-main>
    </el-container>
  </el-container>
</template>
