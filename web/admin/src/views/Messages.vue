<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">
        站内信
        <el-badge v-if="unread > 0" :value="unread" class="unread-badge" />
      </h2>
      <div class="page-actions">
        <el-button :disabled="unread === 0" @click="markAll">全部标记已读</el-button>
        <el-button @click="load">刷新</el-button>
      </div>
    </div>

    <el-empty v-if="!loading && items.length === 0" description="暂无站内信" />

    <div class="message-list">
      <div
        v-for="item in items"
        :key="item.id"
        :class="['message-item', { 'is-read': item.read }]"
        @click="markOne(item)"
      >
        <div class="message-head">
          <span class="message-title">{{ item.title }}</span>
          <span class="text-muted message-time">{{ formatDate(item.createdAt) }}</span>
        </div>
        <div class="message-body">{{ item.body }}</div>
        <div v-if="!item.read" class="message-unread-dot" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { messagesApi, type Message } from '@/api/alerts'
import { formatDate } from '@/utils/format'
import { errorText } from '@/utils/error'

const items = ref<Message[]>([])
const unread = ref(0)
const loading = ref(false)

async function load() {
  loading.value = true
  try {
    const res = await messagesApi.list()
    items.value = res.items ?? []
    unread.value = res.unread ?? 0
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

async function markOne(item: Message) {
  if (item.read) return
  try {
    await messagesApi.markRead([item.id])
    item.read = true
    item.readAt = new Date().toISOString()
    unread.value = Math.max(0, unread.value - 1)
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

async function markAll() {
  try {
    await messagesApi.markRead()
    ElMessage.success('已全部标记为已读')
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

onMounted(load)
</script>

<style scoped>
.page-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
}
.page-title {
  margin: 0;
  font-size: 20px;
  display: flex;
  align-items: center;
  gap: 8px;
}
.page-actions {
  display: flex;
  gap: 8px;
}
.unread-badge {
  transform: translateY(-2px);
}
.message-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.message-item {
  position: relative;
  background: #fff;
  border: 1px solid #ebeef5;
  border-radius: 6px;
  padding: 12px 14px;
  cursor: pointer;
  transition: box-shadow 0.2s;
}
.message-item:hover {
  box-shadow: 0 2px 12px rgba(0, 0, 0, 0.08);
}
.message-item.is-read {
  opacity: 0.68;
}
.message-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 6px;
}
.message-title {
  font-weight: 600;
}
.message-time {
  font-size: 12px;
}
.message-body {
  font-size: 13px;
  color: #606266;
  white-space: pre-wrap;
  word-break: break-word;
}
.message-unread-dot {
  position: absolute;
  top: 14px;
  right: 10px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #f56c6c;
}
</style>
