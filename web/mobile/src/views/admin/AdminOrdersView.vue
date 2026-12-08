<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  Button,
  Cell,
  CellGroup,
  Empty,
  Field,
  Loading,
  NavBar,
  PullRefresh,
  Tag,
  showToast,
} from 'vant'
import { orderApi } from '@/api/orders'
import type { Order } from '@/api/types'
import { formatCents, formatTime } from '@/utils/format'

const keyword = ref('')
const orders = ref<Order[]>([])
const loading = ref(true)
const refreshing = ref(false)

const total = computed(() => orders.value.length)

async function load(): Promise<void> {
  loading.value = true
  try {
    orders.value = await orderApi.list(keyword.value.trim() || undefined)
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

const STATUS_TEXT: Record<string, string> = {
  charging: '充电中', pending_settle: '待结算', settled: '已结算',
}

async function settle(order: Order): Promise<void> {
  try {
    await orderApi.settle(order.id)
    showToast({ type: 'success', message: '结算成功' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="订单管理" />
    <div class="search-bar">
      <Field v-model="keyword" label="搜索" placeholder="姓名 / 手机号" clearable @update:model-value="load" />
    </div>

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading"><Loading type="spinner" /></div>
      <Empty v-else-if="orders.length === 0" image="search" description="暂无订单" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in orders"
          :key="item.id"
          :title="`${item.name || '用户'} · ${item.stationName || '场站'}`"
          :label="`${item.gunCode || ''} ${formatTime(item.startTime || item.startAt)}`"
        >
          <template #value>
            <div class="order-value">
              <Tag size="medium" :type="item.status === 'settled' ? 'success' : (item.status === 'pending_settle' ? 'warning' : 'primary')">
                {{ STATUS_TEXT[item.status] || item.status }}
              </Tag>
              <span class="amount">¥{{ formatCents(item.amountCents) }}</span>
              <Button v-if="item.status === 'pending_settle'" size="mini" type="primary" @click="settle(item)">结算</Button>
            </div>
          </template>
        </Cell>
      </CellGroup>
      <div v-if="!loading && orders.length > 0" class="muted list-foot">共 {{ total }} 条订单</div>
    </PullRefresh>
  </div>
</template>

<style scoped>
.search-bar { padding: 10px 12px 2px; }
.order-value { display: flex; flex-direction: column; align-items: flex-end; gap: 4px; }
.amount { font-weight: 600; }
.list-foot { text-align: center; padding: 12px; font-size: 12px; }
</style>
