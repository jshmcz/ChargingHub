<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">{{ auth.isEndUser ? '我的通知记录' : '通知记录' }}</h2>
    </div>

    <div v-if="!auth.isEndUser" class="table-toolbar">
      <span class="text-muted">按用户筛选</span>
      <el-input
        v-model="keywordFilter"
        placeholder="输入用户姓名或手机号模糊查询"
        clearable
        style="width: 260px"
        @keyup.enter="load"
        @clear="load"
      />
      <el-button @click="load">查询</el-button>
      <el-button @click="keywordFilter = ''; load()">全部</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="940">
        <el-table-column label="类型" width="130">
          <template #default="{ row }">{{ notifyEventText(row.event) }}</template>
        </el-table-column>
        <el-table-column prop="name" label="用户姓名" min-width="120" />
        <el-table-column prop="phone" label="手机号" min-width="140" />
        <el-table-column prop="gunCode" label="枪编号" min-width="170" />
        <el-table-column prop="subject" label="标题" min-width="160" />
        <el-table-column prop="body" label="内容" min-width="240" show-overflow-tooltip />
        <el-table-column label="状态" width="110">
          <template #default="{ row }">{{ notifyStatusText(row.status) }}</template>
        </el-table-column>
        <el-table-column label="时间" min-width="170">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
        </el-table-column>
      </el-table>
    </div>

    <div class="pagination-wrapper">
      <el-pagination
        background
        layout="total, prev, pager, next"
        :total="list.length"
        v-model:current-page="page"
        :page-size="pageSize"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { notificationsApi } from '@/api/notifications'
import type { Notification } from '@/api/types'
import { formatDate, notifyEventText } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'

function notifyStatusText(status: string): string {
  const map: Record<string, string> = {
    queued: '待发送',
    sent: '已发送',
    failed: '发送失败',
    dropped: '已丢弃',
    disabled: '未启用',
    no_email: '无邮箱',
    pile_disabled: '桩已关闭',
  }
  return map[status] || status
}

const auth = useAuthStore()
const loading = ref(false)
const list = ref<Notification[]>([])
const keywordFilter = ref('')
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '加载失败'
}

async function load() {
  loading.value = true
  try {
    list.value = auth.isEndUser
      ? await notificationsApi.list()
      : await notificationsApi.list(keywordFilter.value || undefined)
    page.value = 1
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>
