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
  showConfirmDialog,
  showToast,
} from 'vant'
import { reservationApi } from '@/api/reservations'
import type { Reservation } from '@/api/types'
import {
  formatTime,
  reservationStatusText,
  reservationStatusType,
} from '@/utils/format'

const reservations = ref<Reservation[]>([])
const loading = ref(true)
const refreshing = ref(false)

function canCancel(item: Reservation): boolean {
  return ['pending', 'active'].includes(item.status)
}

async function load(): Promise<void> {
  loading.value = true
  try {
    reservations.value = (await reservationApi.list()) || []
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

async function cancel(item: Reservation): Promise<void> {
  try {
    await showConfirmDialog({ title: '取消预约', message: '确认取消这条预约？' })
  } catch {
    return
  }
  try {
    await reservationApi.cancel(item.id)
    item.status = 'cancelled'
    showToast({ type: 'success', message: '预约已取消' })
  } catch {
    // 统一由 request.ts 提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="预约管理" />

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading">
        <Loading type="spinner" />
      </div>
      <Empty v-else-if="reservations.length === 0" image="search" description="暂无预约" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in reservations"
          :key="item.id"
          :title="item.stationName || '充电场站'"
          :label="`${item.name || ''} ${item.phone || ''}`"
        >
          <template #value>
            <Tag :type="reservationStatusType(item.status)" size="medium">
              {{ reservationStatusText(item.status) }}
            </Tag>
          </template>
          <template #label>
            <div class="col reserve-label">
              <span>枪编号：{{ item.gunCode || item.gunNo || item.gunId }}</span>
              <span>预计启动：{{ formatTime(item.startAt) }}</span>
              <span class="muted">下单时间：{{ formatTime(item.createdAt) }}</span>
            </div>
          </template>
          <template #right-icon>
            <Button
              v-if="canCancel(item)"
              size="mini"
              plain
              type="danger"
              @click="cancel(item)"
            >
              取消
            </Button>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>
  </div>
</template>

<style scoped>
.reserve-label {
  align-items: flex-start;
  gap: 2px;
}
</style>
