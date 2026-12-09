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
  type TagType,
} from 'vant'
import { alertsApi, type Alert } from '@/api/alerts'
import { formatTime } from '@/utils/format'

const alerts = ref<Alert[]>([])
const loading = ref(true)
const refreshing = ref(false)

const LEVEL_TYPE: Record<string, TagType> = {
  info: 'primary',
  warning: 'warning',
  error: 'danger',
}

const LEVEL_TEXT: Record<string, string> = {
  info: '提示',
  warning: '警告',
  error: '严重',
}

const CATEGORY_TEXT: Record<string, string> = {
  pile_offline: '充电桩离线',
  settle_overdraft: '结算透支超限',
}

async function load(): Promise<void> {
  loading.value = true
  try {
    alerts.value = await alertsApi.list()
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

async function ack(item: Alert): Promise<void> {
  try {
    await alertsApi.ack(item.id)
    showToast({ type: 'success', message: '已确认' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="告警中心" />
    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading"><Loading type="spinner" /></div>
      <Empty v-else-if="alerts.length === 0" image="search" description="暂无告警" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in alerts"
          :key="item.id"
          :title="item.title"
          :label="item.detail"
        >
          <template #icon>
            <Tag size="medium" :type="LEVEL_TYPE[item.level] || 'primary'">
              {{ LEVEL_TEXT[item.level] || item.level }}
            </Tag>
          </template>
          <template #value>
            <div class="alert-value">
              <span class="muted text-small">{{ CATEGORY_TEXT[item.category] || item.category }}</span>
              <span class="muted text-small">{{ formatTime(item.createdAt) }}</span>
              <Button
                v-if="item.status !== 'acked'"
                size="mini"
                type="primary"
                plain
                @click="ack(item)"
              >
                确认
              </Button>
              <Tag v-else size="medium" type="success">已处理</Tag>
            </div>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>
  </div>
</template>

<style scoped>
.alert-value {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}
</style>
