<template>
  <div class="login-page">
    <el-card class="login-card">
      <h2 class="login-title">ChargingHub 管理端</h2>
      <el-form
        ref="formRef"
        :model="form"
        :rules="rules"
        label-width="80px"
        @keyup.enter="handleLogin"
      >
        <el-form-item label="用户名" prop="username">
          <el-input v-model="form.username" placeholder="请输入用户名" autocomplete="username" />
        </el-form-item>
        <el-form-item label="密码" prop="password">
          <el-input
            v-model="form.password"
            type="password"
            show-password
            placeholder="请输入密码"
            autocomplete="current-password"
          />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :loading="loading" style="width: 100%" @click="handleLogin">
            登录
          </el-button>
        </el-form-item>
      </el-form>
      <div class="text-muted" style="text-align: center; font-size: 12px">
        设备标识：{{ auth.deviceId }}
      </div>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, type FormInstance, type FormRules } from 'element-plus'
import { useAuthStore } from '@/stores/auth'
import { consumeRedirect } from '@/api/request'

const auth = useAuthStore()
const router = useRouter()
const route = useRoute()
const formRef = ref<FormInstance>()
const loading = ref(false)

const form = reactive({ username: '', password: '' })

const rules: FormRules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}

async function handleLogin() {
  if (!formRef.value) return
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  loading.value = true
  try {
    await auth.login({
      username: form.username,
      password: form.password,
    })
    ElMessage.success('登录成功')
    // 回跳优先级：
    //   1. URL 上的 ?redirect=（H5 端用这个）
    //   2. sessionStorage 里存的路径（PC 端会话过期时由 request.ts 写入）
    //   3. 默认首页
    // 两处都没有才回首页 —— 否则会话过期后用户填了一半的表单就白填了。
    const fromQuery = typeof route.query.redirect === 'string' ? route.query.redirect : ''
    const fromStorage = consumeRedirect()
    const target = fromQuery || fromStorage || '/dashboard'
    // 只允许站内相对路径，防止 open redirect（?redirect=https://evil.com）。
    const safe = target.startsWith('/') && !target.startsWith('//') ? target : '/dashboard'
    router.replace(safe)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '登录失败')
  } finally {
    loading.value = false
  }
}
</script>
