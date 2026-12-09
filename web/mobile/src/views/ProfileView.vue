<script setup lang="ts">
import { onMounted, onUnmounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Badge, Button, Cell, CellGroup, Field, NavBar, Popup, Tag, showConfirmDialog, showToast } from 'vant'
import { authApi } from '@/api/auth'
import { messagesApi } from '@/api/alerts'
import { useAuthStore } from '@/stores/auth'
import { roleText } from '@/utils/format'
import { passwordStrengthError } from '@/utils/password'

const router = useRouter()
const auth = useAuthStore()
const loggingOut = ref(false)

// 站内信未读数（红点）。
const unreadMessages = ref(0)
let unreadTimer: number | undefined

async function refreshUnread(): Promise<void> {
  try {
    const res = await messagesApi.unreadCount()
    unreadMessages.value = res.unread ?? 0
  } catch {
    // 角标不是关键路径，取不到就保持原值。
  }
}

onMounted(() => {
  void refreshUnread()
  unreadTimer = window.setInterval(() => void refreshUnread(), 60000)
})

onUnmounted(() => {
  if (unreadTimer) window.clearInterval(unreadTimer)
})

async function logout(): Promise<void> {
  try {
    await showConfirmDialog({
      title: '退出登录',
      message: '确认退出当前账号？',
      confirmButtonText: '退出',
    })
  } catch {
    return
  }

  loggingOut.value = true
  try {
    await authApi.logout()
  } catch {
    // 即使服务端登出失败，也清理本地会话
  } finally {
    auth.clearAuth()
    loggingOut.value = false
    await router.replace('/login')
  }
}

// 自助改密：校验原密码，成功后所有会话失效，需跳回登录页重新登录。
const pwdOpen = ref(false)
const pwdSaving = ref(false)
const pwdForm = reactive({ oldPassword: '', newPassword: '', confirmPassword: '' })

function openPassword(): void {
  Object.assign(pwdForm, { oldPassword: '', newPassword: '', confirmPassword: '' })
  pwdOpen.value = true
}

async function submitPassword(): Promise<void> {
  if (!pwdForm.oldPassword) {
    showToast('请输入原密码')
    return
  }
  if (pwdForm.newPassword.length < 6) {
    showToast('新密码长度至少 6 位')
    return
  }
  // 口令强度：与后端规则一致，避免提交后才被 400 拒绝。
  const strengthMsg = passwordStrengthError(pwdForm.newPassword)
  if (strengthMsg) {
    showToast(strengthMsg)
    return
  }
  if (pwdForm.newPassword !== pwdForm.confirmPassword) {
    showToast('两次输入的密码不一致')
    return
  }
  pwdSaving.value = true
  try {
    await authApi.changePassword(pwdForm.oldPassword, pwdForm.newPassword)
    showToast({ type: 'success', message: '密码已修改，请重新登录' })
    pwdOpen.value = false
    auth.clearAuth()
    await router.replace('/login')
  } catch {
    // 统一由 request.ts 提示
  } finally {
    pwdSaving.value = false
  }
}
</script>

<template>
  <div class="page">
    <NavBar title="我的" />

    <div class="profile-card">
      <div class="avatar">{{ (auth.user?.name || 'U').slice(0, 1) }}</div>
      <div class="flex-1">
        <div class="profile-name">{{ auth.user?.name || '未登录用户' }}</div>
        <div class="muted">{{ auth.user?.phone || '--' }}</div>
      </div>
      <Tag type="primary" size="medium">{{ roleText(auth.role) }}</Tag>
    </div>

    <CellGroup inset>
      <Cell title="用户" :value="auth.user ? `${auth.user.name || '—'}（${auth.user.phone || '—'}）` : '-'" />
      <Cell title="邮箱" :value="auth.user?.email || '-'" />
    </CellGroup>

    <div class="section-title">功能</div>
    <CellGroup inset>
      <Cell title="预约记录" icon="calendar-o" is-link to="/reservations" />
      <!-- 站内信入口带未读红点：余额预警、订单退款这类消息只有这里能看到 -->
      <Cell title="站内信" icon="chat-o" is-link to="/messages">
        <template #value>
          <Badge v-if="unreadMessages > 0" :content="unreadMessages > 99 ? '99+' : String(unreadMessages)" />
        </template>
      </Cell>
      <Cell title="通知记录" icon="bell" is-link to="/notifications" />
      <Cell title="修改密码" icon="shield-o" is-link @click="openPassword" />
      <Cell v-if="auth.isManager" title="管理入口" icon="setting-o" is-link to="/admin" />
    </CellGroup>

    <div class="logout-wrap">
      <Button block round type="danger" plain :loading="loggingOut" @click="logout">
        退出登录
      </Button>
    </div>

    <Popup v-model:show="pwdOpen" position="bottom" round>
      <div class="popup-title">修改密码</div>
      <div class="popup-form">
        <Field v-model="pwdForm.oldPassword" label="原密码" type="password" placeholder="请输入原密码" />
        <Field v-model="pwdForm.newPassword" label="新密码" type="password" placeholder="至少 6 位" />
        <Field v-model="pwdForm.confirmPassword" label="确认密码" type="password" placeholder="再次输入新密码" />
      </div>
      <div class="muted" style="padding: 0 16px 8px; font-size: 12px">
        修改成功后当前账号的所有登录会话都会失效，需要用新密码重新登录。
      </div>
      <div class="form-actions">
        <Button block @click="pwdOpen = false">取消</Button>
        <Button block type="primary" :loading="pwdSaving" @click="submitPassword">确定</Button>
      </div>
    </Popup>
  </div>
</template>

<style scoped>
.profile-card {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 12px;
  padding: 20px 16px;
  background: var(--ch-card);
  border-radius: var(--ch-radius);
}

.avatar {
  width: 48px;
  height: 48px;
  border-radius: 50%;
  background: var(--ch-primary);
  color: #fff;
  font-size: 20px;
  text-align: center;
  line-height: 48px;
}

.profile-name {
  font-size: 16px;
  font-weight: 600;
  margin-bottom: 2px;
}

.logout-wrap {
  padding: 24px 12px;
}

.popup-title {
  padding: 16px;
  font-size: 15px;
  font-weight: 600;
  text-align: center;
}

.form-actions {
  display: flex;
  gap: 10px;
  padding: 12px 16px calc(16px + env(safe-area-inset-bottom));
}

.form-actions :deep(.van-button) {
  flex: 1;
}
</style>
