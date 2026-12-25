<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, hasPerm, ITEM_CATALOG, sessionState } from '@/api/client'

const props = defineProps<{ initialCharId?: number }>()

const charIdInput = ref(props.initialCharId ? String(props.initialCharId) : '')
const serverIdInput = ref('grain_game_dev')
const mails = ref<any[]>([])
const mailStats = ref({ unread: 0, unclaimed: 0, total: 0 })

const mailTitle = ref('系统补偿通知')
const mailContent = ref('感谢您的支持，请查收附件奖励！')
const mailGold = ref(300)
const mailTpl = ref<number | undefined>(2010001)
const mailCount = ref(2)
const mailReason = ref('compensation')

async function loadMails() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请输入 Character ID')
  try {
    const res = await apiRequest<any>(
      'GET',
      `/api/gm/characters/${id}/mails?serverId=${encodeURIComponent(serverIdInput.value)}`,
    )
    mails.value = res.headers || []
    mailStats.value = { unread: res.unread || 0, unclaimed: res.unclaimed || 0, total: res.total || 0 }
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

watch(
  () => props.initialCharId,
  (v) => {
    if (v) {
      charIdInput.value = String(v)
      loadMails()
    }
  },
  { immediate: true },
)

function buildItems() {
  return mailTpl.value && mailCount.value > 0 ? [{ templateId: mailTpl.value, count: mailCount.value }] : []
}

async function sendTargetedMail() {
  const id = Number(charIdInput.value)
  if (!id) return ElMessage.warning('请输入收件角色 ID')
  try {
    const res = await apiRequest<{ mailId?: number; approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      '/api/gm/mails/send',
      {
        toCharacterId: id,
        title: mailTitle.value,
        content: mailContent.value,
        gold: mailGold.value,
        items: buildItems(),
        reason: mailReason.value,
      },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`大额附件定向邮件已提交审批单 ${res.ticket?.id} 等待复核`)
    } else {
      ElMessage.success(`定向邮件已发送 (Mail ID: ${res.mailId})`)
      await loadMails()
    }
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function sendGlobalMail() {
  try {
    const res = await apiRequest<{ globalMailId?: number; approvalRequired?: boolean; ticket?: { id: string } }>(
      'POST',
      '/api/gm/mails/global',
      {
        serverId: serverIdInput.value,
        title: mailTitle.value,
        content: mailContent.value,
        gold: mailGold.value,
        items: buildItems(),
        reason: mailReason.value,
      },
    )
    if (res.approvalRequired) {
      ElMessage.warning(`全服广播邮件已提交审批单 ${res.ticket?.id}，请等待复核员在「高危审批中心」批准`)
    } else {
      ElMessage.success(`全服广播邮件已发布 (Global Mail ID: ${res.globalMailId})`)
    }
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function deleteMail(mailId: number) {
  const id = Number(charIdInput.value)
  if (!id) return
  try {
    await apiRequest('DELETE', `/api/gm/characters/${id}/mails/${mailId}`)
    ElMessage.success(`邮件 #${mailId} 已删除`)
    await loadMails()
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}
</script>

<template>
  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>发送 GM 定向邮件 / 全服广播邮件</span>
        <el-tag size="small" type="warning">全服邮件或金币 ≥ {{ sessionState.approvalGoldThreshold }} 需审批</el-tag>
      </div>
    </template>
    <el-form label-width="95px" size="small">
      <el-row :gutter="16">
        <el-col :xs="24" :md="8">
          <el-form-item label="目标角色 ID">
            <el-input v-model="charIdInput" placeholder="定向发信目标 Character ID" />
          </el-form-item>
        </el-col>
        <el-col :xs="24" :md="8">
          <el-form-item label="全服目标服">
            <el-input v-model="serverIdInput" placeholder="留空表示所有区服" />
          </el-form-item>
        </el-col>
        <el-col :xs="24" :md="8">
          <el-form-item label="申请理由">
            <el-input v-model="mailReason" placeholder="写入审批与审计日志" />
          </el-form-item>
        </el-col>
      </el-row>
      <el-form-item label="邮件标题">
        <el-input v-model="mailTitle" />
      </el-form-item>
      <el-form-item label="邮件正文">
        <el-input v-model="mailContent" type="textarea" :rows="2" />
      </el-form-item>
      <el-row :gutter="16">
        <el-col :xs="24" :md="8">
          <el-form-item label="附带金币">
            <el-input-number v-model="mailGold" :min="0" :step="100" />
          </el-form-item>
        </el-col>
        <el-col :xs="24" :md="10">
          <el-form-item label="附带道具">
            <el-select v-model="mailTpl" clearable placeholder="无附件道具" style="width: 100%">
              <el-option v-for="item in ITEM_CATALOG" :key="item.templateId" :label="`${item.templateId} - ${item.name}`" :value="item.templateId" />
            </el-select>
          </el-form-item>
        </el-col>
        <el-col :xs="24" :md="6">
          <el-form-item label="数量">
            <el-input-number v-model="mailCount" :min="0" :max="99" />
          </el-form-item>
        </el-col>
      </el-row>
      <el-form-item>
        <el-button v-if="hasPerm('mail:send_direct')" type="primary" @click="sendTargetedMail">发送定向 GM 邮件</el-button>
        <el-button v-if="hasPerm('mail:send_broadcast')" type="warning" @click="sendGlobalMail">提交全服广播邮件(需审批)</el-button>
        <el-button v-if="hasPerm('player:read')" @click="loadMails">刷新角色邮箱</el-button>
      </el-form-item>
    </el-form>
  </el-card>

  <el-card class="page-card" shadow="never">
    <template #header>
      <div class="section-title">
        <span>角色邮箱内容</span>
        <div style="display: flex; gap: 8px">
          <el-tag type="info">总计 {{ mailStats.total }}</el-tag>
          <el-tag type="danger">未读 {{ mailStats.unread }}</el-tag>
          <el-tag type="warning">待领附件 {{ mailStats.unclaimed }}</el-tag>
        </div>
      </div>
    </template>
    <el-table :data="mails" size="small" border stripe empty-text="暂无邮件或尚未加载">
      <el-table-column prop="mail_id" label="Mail ID" width="110" />
      <el-table-column prop="title" label="标题" min-width="180" />
      <el-table-column prop="from_name" label="发件人" width="120" />
      <el-table-column prop="gold" label="金币" width="90" />
      <el-table-column label="状态" width="160">
        <template #default="{ row }">
          <el-tag size="small" :type="row.read ? 'info' : 'danger'">{{ row.read ? '已读' : '未读' }}</el-tag>
          <el-tag v-if="row.has_attachments" size="small" :type="row.claimed ? 'success' : 'warning'" style="margin-left: 6px">
            {{ row.claimed ? '已领' : '未领' }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column v-if="hasPerm('mail:send_direct')" label="操作" width="90">
        <template #default="{ row }">
          <el-button type="danger" link size="small" @click="deleteMail(row.mail_id)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-card>
</template>
