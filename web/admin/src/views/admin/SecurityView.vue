<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import { apiRequest, loadSession, sessionState } from '@/api/client'

defineProps<{ onboarding: boolean }>()

const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const changingPwd = ref(false)

const totpSecret = ref('')
const totpUri = ref('')
const totpVerifyCode = ref('')
const disablePassword = ref('')
const disableCode = ref('')

async function changePassword() {
  if (!currentPassword.value || !newPassword.value) {
    return ElMessage.warning('请填写当前密码和新密码')
  }
  if (newPassword.value !== confirmPassword.value) {
    return ElMessage.warning('两次输入的新密码不一致')
  }
  changingPwd.value = true
  try {
    const res = await apiRequest<{ csrfToken: string }>('POST', '/api/auth/change-password', {
      currentPassword: currentPassword.value,
      newPassword: newPassword.value,
    })
    sessionState.csrfToken = res.csrfToken
    currentPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
    await loadSession()
    ElMessage.success('密码修改成功，所有旧会话已吊销')
  } catch (e: any) {
    ElMessage.error(e.message)
  } finally {
    changingPwd.value = false
  }
}

async function setupMFA() {
  try {
    const res = await apiRequest<{ secret: string; otpauthUri: string }>('POST', '/api/auth/mfa/setup')
    totpSecret.value = res.secret
    totpUri.value = res.otpauthUri
    ElMessage.info('请在验证器（Google Authenticator / 飞书 / 1Password）中导入密钥后输入 6 位码确认')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function enableMFA() {
  if (!totpVerifyCode.value.trim()) return ElMessage.warning('请输入 6 位动态验证码')
  try {
    await apiRequest('POST', '/api/auth/mfa/enable', { code: totpVerifyCode.value.trim() })
    totpSecret.value = ''
    totpUri.value = ''
    totpVerifyCode.value = ''
    await loadSession()
    ElMessage.success('TOTP 双因素认证已启用')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}

async function disableMFA() {
  if (!disablePassword.value) return ElMessage.warning('请输入当前密码')
  try {
    await apiRequest('POST', '/api/auth/mfa/disable', {
      password: disablePassword.value,
      code: disableCode.value.trim(),
    })
    disablePassword.value = ''
    disableCode.value = ''
    await loadSession()
    ElMessage.success('TOTP 双因素认证已关闭')
  } catch (e: any) {
    ElMessage.error(e.message)
  }
}
</script>

<template>
  <el-alert
    v-if="onboarding && sessionState.user?.mustChangePassword"
    title="安全策略要求：您正在使用初始/重置密码，必须先修改密码才能进入业务控制台。"
    type="warning"
    show-icon
    :closable="false"
    style="margin-bottom: 16px"
  />
  <el-alert
    v-if="onboarding && sessionState.user?.requireMfa && !sessionState.user?.totpEnabled"
    title="安全策略要求：当前环境强制开启 MFA（TOTP），请先完成双因素认证绑定。"
    type="error"
    show-icon
    :closable="false"
    style="margin-bottom: 16px"
  />

  <el-row :gutter="16">
    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header><div class="section-title">修改登录密码</div></template>
        <el-form label-position="top" size="small">
          <el-form-item label="当前密码">
            <el-input v-model="currentPassword" type="password" show-password />
          </el-form-item>
          <el-form-item label="新密码（至少 10 位，含大小写/数字/符号中至少 3 类）">
            <el-input v-model="newPassword" type="password" show-password />
          </el-form-item>
          <el-form-item label="确认新密码">
            <el-input v-model="confirmPassword" type="password" show-password />
          </el-form-item>
          <el-button type="primary" :loading="changingPwd" @click="changePassword">保存新密码</el-button>
        </el-form>
      </el-card>
    </el-col>

    <el-col :xs="24" :md="12">
      <el-card class="page-card" shadow="never">
        <template #header>
          <div class="section-title">
            <span>TOTP 双因素认证 (MFA)</span>
            <el-tag :type="sessionState.user?.totpEnabled ? 'success' : 'warning'" size="small">
              {{ sessionState.user?.totpEnabled ? '已启用' : '未启用' }}
            </el-tag>
          </div>
        </template>

        <div v-if="!sessionState.user?.totpEnabled">
          <p style="font-size: 13px; color: #8b949e; margin-top: 0">
            兼容 Google Authenticator、飞书验证器、Microsoft Authenticator 与 1Password（RFC 6238）。
          </p>
          <el-button type="primary" size="small" @click="setupMFA">生成 TOTP 绑定密钥</el-button>

          <div v-if="totpSecret" style="margin-top: 14px; padding: 12px; background: #0d1117; border: 1px solid #30363d; border-radius: 6px">
            <div style="font-size: 12px; color: #8b949e">Base32 密钥（手动输入）：</div>
            <div style="font-family: monospace; font-size: 14px; color: #58a6ff; word-break: break-all; margin: 4px 0 10px">{{ totpSecret }}</div>
            <div style="font-size: 12px; color: #8b949e">OTPAuth URI：</div>
            <div style="font-family: monospace; font-size: 11px; color: #c9d1d9; word-break: break-all; margin: 4px 0 12px">{{ totpUri }}</div>
            <div style="display: flex; gap: 8px">
              <el-input v-model="totpVerifyCode" maxlength="6" placeholder="输入 6 位动态验证码" size="small" />
              <el-button type="success" size="small" @click="enableMFA">确认启用</el-button>
            </div>
          </div>
        </div>

        <div v-else>
          <el-alert
            v-if="sessionState.user?.requireMfa"
            title="当前服务端开启了 requireMfa=true，不允许自行关闭 MFA。"
            type="info"
            :closable="false"
            style="margin-bottom: 12px"
          />
          <el-form v-else label-position="top" size="small">
            <el-form-item label="当前密码">
              <el-input v-model="disablePassword" type="password" show-password />
            </el-form-item>
            <el-form-item label="当前 6 位 TOTP 验证码">
              <el-input v-model="disableCode" maxlength="6" />
            </el-form-item>
            <el-button type="danger" plain @click="disableMFA">解绑 MFA</el-button>
          </el-form>
        </div>
      </el-card>
    </el-col>
  </el-row>
</template>
