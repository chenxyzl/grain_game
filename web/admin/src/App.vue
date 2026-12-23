<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import { authState, saveAuthState, type ConsoleRole } from '@/api/client'
import PlayersView from '@/views/gm/PlayersView.vue'
import ItemsView from '@/views/gm/ItemsView.vue'
import MailsView from '@/views/gm/MailsView.vue'
import OverviewView from '@/views/ops/OverviewView.vue'
import ControlView from '@/views/ops/ControlView.vue'
import MetricsAuditView from '@/views/ops/MetricsAuditView.vue'

const activeRole = ref<ConsoleRole>('gm')
const activeMenu = ref('gm-players')
const selectedCharId = ref<number | undefined>(undefined)
const tokenDialogVisible = ref(false)

function switchRole(role: ConsoleRole) {
  activeRole.value = role
  activeMenu.value = role === 'gm' ? 'gm-players' : 'ops-overview'
}

function jumpToChar(charId: number, target: 'gm-items' | 'gm-mails') {
  selectedCharId.value = charId
  activeRole.value = 'gm'
  activeMenu.value = target
}

function onSaveTokens() {
  saveAuthState()
  tokenDialogVisible.value = false
  ElMessage.success('鉴权令牌已保存到当前浏览器会话')
}
</script>

<template>
  <el-container style="height: 100vh">
    <el-aside width="230px" style="background: #11161d; border-right: 1px solid #30363d">
      <div style="padding: 18px 16px; border-bottom: 1px solid #30363d">
        <div style="font-size: 17px; font-weight: 700; letter-spacing: 0.5px">GRAIN FRONTIER</div>
        <div style="font-size: 12px; color: #8b949e; margin-top: 4px">
          {{ activeRole === 'gm' ? 'GM 游戏管理后台' : 'Ops 游戏运维后台' }}
        </div>
      </div>

      <el-menu
        :default-active="activeMenu"
        background-color="#11161d"
        text-color="#c9d1d9"
        active-text-color="#58a6ff"
        style="border-right: none"
        @select="(k: string) => (activeMenu = k)"
      >
        <template v-if="activeRole === 'gm'">
          <el-menu-item index="gm-players">
            <el-icon><User /></el-icon>
            <span>账号与角色管理</span>
          </el-menu-item>
          <el-menu-item index="gm-items">
            <el-icon><Box /></el-icon>
            <span>道具与金币管理</span>
          </el-menu-item>
          <el-menu-item index="gm-mails">
            <el-icon><Message /></el-icon>
            <span>邮件与全服补偿</span>
          </el-menu-item>
        </template>

        <template v-else>
          <el-menu-item index="ops-overview">
            <el-icon><Monitor /></el-icon>
            <span>集群与多协议总览</span>
          </el-menu-item>
          <el-menu-item index="ops-control">
            <el-icon><Setting /></el-icon>
            <span>维护与动态调控</span>
          </el-menu-item>
          <el-menu-item index="ops-metrics">
            <el-icon><Document /></el-icon>
            <span>指标与审计日志</span>
          </el-menu-item>
        </template>
      </el-menu>
    </el-aside>

    <el-container>
      <el-header
        height="58px"
        style="background: #161b22; border-bottom: 1px solid #30363d; display: flex; align-items: center; justify-content: space-between; padding: 0 20px"
      >
        <el-segmented
          :model-value="activeRole"
          :options="[
            { label: 'GM 游戏管理后台', value: 'gm' },
            { label: 'Ops 游戏运维后台', value: 'ops' },
          ]"
          @change="(v: ConsoleRole) => switchRole(v)"
        />

        <div style="display: flex; align-items: center; gap: 12px">
          <el-tag :type="authState.gmToken ? 'success' : 'info'" size="small">
            GM Token {{ authState.gmToken ? '已配置' : '未配置' }}
          </el-tag>
          <el-tag :type="authState.opsToken ? 'success' : 'info'" size="small">
            Ops Token {{ authState.opsToken ? '已配置' : '未配置' }}
          </el-tag>
          <el-button type="primary" plain size="small" @click="tokenDialogVisible = true">
            <el-icon style="margin-right: 4px"><Key /></el-icon>
            鉴权设置 ({{ authState.operator }})
          </el-button>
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
        <MetricsAuditView v-else-if="activeMenu === 'ops-metrics'" />
      </el-main>
    </el-container>
  </el-container>

  <el-dialog v-model="tokenDialogVisible" title="后台鉴权与操作员设置" width="460px">
    <el-form label-width="100px">
      <el-form-item label="操作员名称">
        <el-input v-model="authState.operator" placeholder="记录到审计日志的姓名/工号" />
      </el-form-item>
      <el-form-item label="GM Token">
        <el-input v-model="authState.gmToken" type="password" show-password placeholder="对应 GRAIN_ADMIN_GM_TOKEN" />
      </el-form-item>
      <el-form-item label="Ops Token">
        <el-input v-model="authState.opsToken" type="password" show-password placeholder="对应 GRAIN_ADMIN_OPS_TOKEN" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="tokenDialogVisible = false">取消</el-button>
      <el-button type="primary" @click="onSaveTokens">保存</el-button>
    </template>
  </el-dialog>
</template>
