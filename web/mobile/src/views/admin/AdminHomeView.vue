<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Badge, Cell, CellGroup, NavBar, Tag } from 'vant'
import { messagesApi } from '@/api/alerts'
import { useAuthStore } from '@/stores/auth'
import { roleText } from '@/utils/format'

const auth = useAuthStore()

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
</script>

<template>
  <div class="page--plain">
    <NavBar title="管理后台" />

    <div class="card card--pad admin-head">
      <div class="row-between">
        <span>当前角色</span>
        <Tag type="primary" size="medium">{{ roleText(auth.role) }}</Tag>
      </div>
    </div>

    <CellGroup inset>
      <Cell title="用户管理" label="查询、创建与编辑用户" icon="friends-o" is-link to="/admin/users" />
      <Cell title="场站管理" label="场站、充电桩与充电枪" icon="shop-o" is-link to="/admin/stations" />
      <Cell title="预约管理" label="查看与取消本租户预约" icon="calendar-o" is-link to="/admin/reservations" />
      <Cell title="订单管理" label="查询订单与手动结算" icon="orders-o" is-link to="/admin/orders" />
      <Cell title="充值 / 退款" label="钱包余额与现金流水" icon="balance-list-o" is-link to="/admin/wallet" />
      <Cell title="告警中心" label="桩离线、结算失败等异常告警" icon="warning-o" is-link to="/admin/alerts" />
      <Cell title="站内信" label="平台消息与未读提醒" icon="chat-o" is-link to="/admin/messages">
        <template #value>
          <Badge v-if="unreadMessages > 0" :content="unreadMessages > 99 ? '99+' : String(unreadMessages)" />
        </template>
      </Cell>
      <Cell title="设备指令" label="远程重启与计费模型下发记录" icon="cluster-o" is-link to="/admin/device-commands" />
      <Cell
        v-if="auth.canConfigSmtp"
        title="SMTP 邮件配置"
        label="租户自己的发件邮箱与授权码"
        icon="bell-o"
        is-link
        to="/admin/smtp"
      />
      <Cell
        v-if="auth.role === 'super' || auth.role === 'tenant_admin'"
        title="审计日志"
        label="关键操作留痕"
        icon="records"
        is-link
        to="/admin/audit-logs"
      />
    </CellGroup>

    <div class="card card--pad admin-note">
      <p class="muted">租户管理员可管理用户、场站、预约与资金。</p>
      <p class="muted">所有金额以分为单位提交，页面展示时换算为元。</p>
    </div>
  </div>
</template>

<style scoped>
.admin-head {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.admin-line {
  font-size: 13px;
}

.tenant-id {
  max-width: 60%;
}

.admin-note p {
  margin: 4px 0;
  line-height: 1.5;
}
</style>
