<script setup lang="ts">
import { onMounted, ref } from 'vue'
import {
  Button,
  Cell,
  CellGroup,
  Empty,
  Loading,
  NavBar,
  PullRefresh,
  Tag,
  showToast,
} from 'vant'
import { messagesApi, type Message } from '@/api/alerts'
import { formatTime } from '@/utils/format'

/**
 * 充电用户视角的站内信。
 *
 * 为什么要单独做一个用户端页面：
 * 站内信里有一类是**只有用户该看的** —— 余额预警、订单退款、
 * 异常充电提醒。早期这些消息只发到邮箱，邮箱没配 SMTP 就彻底丢失；
 * 站内信通道建好之后，H5 用户端却只能进管理后台才看得到
 * （/admin/messages 的角色白名单是 super/tenant_admin/operator），
 * 普通充电用户根本没有任何入口 —— 消息发了等于没发。
 */
const messages = ref<Message[]>([])
const unread = ref(0)
const loading = ref(true)
const refreshing = ref(false)

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await messagesApi.list()
    messages.value = res.items ?? []
    unread.value = res.unread ?? 0
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

async function markAllRead(): Promise<void> {
  try {
    await messagesApi.markRead()
    showToast({ type: 'success', message: '已全部标记为已读' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="站内信" />
    <div v-if="unread > 0" class="message-bar">
      <span class="muted">{{ unread }} 条未读</span>
      <Button size="mini" type="primary" plain @click="markAllRead">全部已读</Button>
    </div>
    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading"><Loading type="spinner" /></div>
      <Empty v-else-if="messages.length === 0" image="search" description="暂无站内信" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in messages"
          :key="item.id"
          :title="item.title"
          :label="item.body"
        >
          <template #value>
            <div class="message-value">
              <span class="muted text-small">{{ formatTime(item.createdAt) }}</span>
              <Tag v-if="!item.read" size="medium" type="danger">未读</Tag>
            </div>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>
  </div>
</template>

<style scoped>
.message-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 16px 2px;
}

.message-value {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}
</style>
