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
              <span class="muted text-small">{{ item.name || '' }} {{ item.phone || '' }}</span>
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
