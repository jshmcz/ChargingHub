<template>
  <el-container class="app-layout">
    <el-aside :class="['app-aside', { 'is-collapsed': isCollapsed }]">
      <div class="app-logo">{{ isCollapsed ? 'CH' : 'ChargingHub' }}</div>
      <el-menu
        class="app-menu"
        :default-active="route.path"
        :collapse="isCollapsed"
        :router="true"
        background-color="#001529"
        text-color="#bfcbd9"
        active-text-color="#409eff"
      >
        <el-menu-item v-for="item in menus" :key="item.path" :index="item.path">
          <el-icon><component :is="item.meta?.icon" /></el-icon>
          <template #title>
            <span class="menu-title">
              {{ item.meta?.title }}
              <!--
                站内信未读红点。
                早期站内信只在消息页内部显示未读数，用户根本不知道有新消息，
                于是「余额预警」「订单异常提醒」这类消息从来没人看。
              -->
              <el-badge
                v-if="item.name === 'Messages' && unreadMessages > 0"
                :value="unreadMessages"
                :max="99"
                class="menu-badge"
              />
            </span>
          </template>
        </el-menu-item>
      </el-menu>
    </el-aside>

    <el-container>
      <el-header class="app-header">
        <div class="app-header-left">
          <el-button text @click="isCollapsed = !isCollapsed">
            <el-icon><component :is="isCollapsed ? 'Expand' : 'Fold'" /></el-icon>
          </el-button>
          <span>{{ route.meta.title || 'ChargingHub' }}</span>
        </div>
        <div class="app-header-right">
          <el-tag size="small" effect="dark">{{ roleLabel }}</el-tag>
          <span class="text-muted">{{ auth.user?.name || auth.user?.phone || '' }}</span>
          <el-button size="small" @click="pwdVisible = true">修改密码</el-button>
          <el-button size="small" @click="handleLogout">退出</el-button>
        </div>
      </el-header>
      <el-main class="app-main">
        <router-view />
      </el-main>
    </el-container>

    <el-dialog v-model="pwdVisible" title="修改密码" width="420px">
      <el-form ref="pwdFormRef" :model="pwdForm" :rules="pwdRules" label-width="90px">
        <el-form-item label="原密码" prop="oldPassword">
          <el-input v-model="pwdForm.oldPassword" type="password" show-password autocomplete="current-password" />
        </el-form-item>
        <el-form-item label="新密码" prop="newPassword">
          <el-input v-model="pwdForm.newPassword" type="password" show-password autocomplete="new-password" />
        </el-form-item>
        <el-form-item label="确认密码" prop="confirmPassword">
          <el-input v-model="pwdForm.confirmPassword" type="password" show-password autocomplete="new-password" />
        </el-form-item>
      </el-form>
      <div class="text-muted" style="font-size: 12px">
        修改成功后当前账号的所有登录会话都会失效，需要用新密码重新登录。
      </div>
      <template #footer>
        <el-button @click="pwdVisible = false">取消</el-button>
        <el-button type="primary" :loading="pwdSaving" @click="submitPassword">确定</el-button>
      </template>
    </el-dialog>
  </el-container>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useAuthStore } from '@/stores/auth'
import { appRoutes } from '@/router/routes'
import { authApi } from '@/api/auth'
import { messagesApi } from '@/api/alerts'
import type { Role } from '@/api/types'
import { passwordStrengthError } from '@/utils/password'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const isCollapsed = ref(false)

function updateCollapse() {
  isCollapsed.value = window.innerWidth < 900
}

// 站内信未读数（导航栏红点）。
const unreadMessages = ref(0)
let unreadTimer: number | undefined

async function refreshUnread(): Promise<void> {
  try {
    const res = await messagesApi.unreadCount()
    unreadMessages.value = res.unread ?? 0
  } catch {
    // 角标不是关键路径，取不到就保持原值，不打扰用户。
  }
}

onMounted(() => {
  updateCollapse()
  window.addEventListener('resize', updateCollapse)
  void refreshUnread()
  // 每分钟刷新一次红点。
  unreadTimer = window.setInterval(() => void refreshUnread(), 60000)
})

onUnmounted(() => {
  window.removeEventListener('resize', updateCollapse)
  if (unreadTimer) window.clearInterval(unreadTimer)
})

// 切换页面后立即刷新：站内信页会把消息标记为已读，回来时红点要同步归零。
watch(
  () => route.path,
  () => void refreshUnread(),
)

const roleLabel = computed(() => {
  const labels: Record<Role | '', string> = {
    super: '平台超管',
    tenant_admin: '租户管理员',
    operator: '操作员',
    user: '充电用户',
    '': '',
  }
  return labels[auth.role]
})

const menus = computed(() =>
  appRoutes.filter((item) => {
    const roles = item.meta?.roles
    return !roles || roles.includes(auth.role as Role)
  }),
)

async function handleLogout() {
  try {
    await ElMessageBox.confirm('确认退出登录？', '提示', { type: 'warning' })
  } catch {
    return
  }
  await auth.logout()
  router.push('/login')
}

// 自助改密：校验原密码，成功后所有会话失效，需跳回登录页重新登录。
const pwdVisible = ref(false)
const pwdSaving = ref(false)
const pwdFormRef = ref<FormInstance>()
const pwdForm = reactive({ oldPassword: '', newPassword: '', confirmPassword: '' })

const pwdRules: FormRules = {
  oldPassword: [{ required: true, message: '请输入原密码', trigger: 'blur' }],
  newPassword: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    {
      // 口令强度：与后端规则一致，避免提交后才被 400 拒绝。
      validator: (_rule, value, callback) => {
        const msg = passwordStrengthError(String(value ?? ''))
        callback(msg ? new Error(msg) : undefined)
      },
      trigger: 'blur',
    },
  ],
  confirmPassword: [
    { required: true, message: '请再次输入新密码', trigger: 'blur' },
    {
      validator: (_rule, value: string, callback: (error?: Error) => void) => {
        if (value !== pwdForm.newPassword) callback(new Error('两次输入的密码不一致'))
        else callback()
      },
      trigger: 'blur',
    },
  ],
}

async function submitPassword() {
  if (!pwdFormRef.value) return
  try {
    await pwdFormRef.value.validate()
  } catch {
    return
  }
  pwdSaving.value = true
  try {
    await authApi.changePassword(pwdForm.oldPassword, pwdForm.newPassword)
    ElMessage.success('密码已修改，请重新登录')
    pwdVisible.value = false
    Object.assign(pwdForm, { oldPassword: '', newPassword: '', confirmPassword: '' })
    await auth.logout()
    router.push('/login')
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '修改失败')
  } finally {
    pwdSaving.value = false
  }
}
</script>
