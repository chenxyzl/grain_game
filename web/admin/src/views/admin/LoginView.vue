<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import { ApiError, loginAdmin } from '@/api/client'

const emit = defineEmits<{ (e: 'logged-in'): void }>()

const username = ref('')
const password = ref('')
const totpCode = ref('')
const needTotp = ref(false)
const loading = ref(false)

async function submit() {
  if (!username.value.trim() || !password.value) {
    return ElMessage.warning('请输入用户名和密码')
  }
  loading.value = true
  try {
    await loginAdmin(username.value.trim(), password.value, totpCode.value.trim())
    ElMessage.success('登录成功')
    emit('logged-in')
  } catch (e: any) {
    if (e instanceof ApiError && e.code === 'MFA_CODE_REQUIRED') {
      needTotp.value = true
      ElMessage.warning('该账号已开启 MFA，请输入 6 位动态验证码')
    } else {
      ElMessage.error(e.message || '登录失败')
    }
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div style="min-height: 100vh; display: flex; align-items: center; justify-content: center; background: #0d1117; padding: 20px">
    <el-card class="page-card" shadow="never" style="width: 420px; padding: 12px">
      <div style="text-align: center; margin-bottom: 24px">
        <div style="font-size: 22px; font-weight: 700; letter-spacing: 0.8px">GRAIN FRONTIER</div>
        <div style="font-size: 13px; color: #8b949e; margin-top: 6px">实名制 GM · Ops · 安全治理后台</div>
      </div>

      <el-form label-position="top" @submit.prevent="submit">
        <el-form-item label="管理员账号">
          <el-input v-model="username" placeholder="例如 superadmin 或实名工号" autocomplete="username" />
        </el-form-item>
        <el-form-item label="登录密码">
          <el-input v-model="password" type="password" show-password placeholder="请输入密码" autocomplete="current-password" />
        </el-form-item>
        <el-form-item :label="needTotp ? 'MFA 动态验证码（必填）' : 'MFA 动态验证码（如已绑定）'">
          <el-input v-model="totpCode" maxlength="6" placeholder="6 位 TOTP 验证码" autocomplete="one-time-code" />
        </el-form-item>
        <el-button type="primary" native-type="submit" :loading="loading" style="width: 100%; margin-top: 8px">
          登录管理后台
        </el-button>
      </el-form>

      <div style="margin-top: 18px; font-size: 12px; color: #8b949e; line-height: 1.6">
        所有操作均记录实名审计日志。首次使用冷启动超管账号登录后需立即修改初始密码。
      </div>
    </el-card>
  </div>
</template>
