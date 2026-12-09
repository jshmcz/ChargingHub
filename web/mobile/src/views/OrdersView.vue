<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Cell, CellGroup, Collapse, CollapseItem, Empty, Loading, NavBar, PullRefresh, Tag } from 'vant'
import { orderApi } from '@/api/orders'
import type { Order } from '@/api/types'
import { formatCents, formatKwh, formatTime, orderStatusText, orderStatusType } from '@/utils/format'

const orders = ref<Order[]>([])
const loading = ref(true)
const refreshing = ref(false)

// 金额展示口径：
// 充电中 / 待结算显示「实时金额」（按当前电量算出的实时预估账单，与用户端实时扣减同源），
// 结算后显示最终账单金额。
// pending_settle 也要用实时金额：用户点停止后到结算前（最长 24h）钱包已被实时扣款，
// 若显示 0 元，用户会以为没扣钱或系统故障。后端在该状态同样返回 liveAmountCents。
function displayAmount(item: Order): number {
  if (item.status === 'charging' || item.status === 'pending_settle') {
    return item.liveAmountCents ?? item.amountCents ?? 0
  }
  return item.amountCents ?? 0
}

async function load(): Promise<void> {
  loading.value = true
  try {
    orders.value = await orderApi.mine()
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

onMounted(load)
</script>

<template>
  <div class="page">
    <NavBar title="充电订单" />

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading">
        <Loading type="spinner" />
      </div>
      <Empty v-else-if="orders.length === 0" image="search" description="暂无充电订单" />
      <div v-else>
        <div v-for="item in orders" :key="item.id" class="order-card">
          <CellGroup inset>
            <Cell
              :title="item.stationName || `订单 ${String(item.orderNo ?? item.id).slice(0, 16)}`"
            >
              <template #value>
                <div class="col order-value">
                  <Tag :type="orderStatusType(item.status)" size="medium">
                    {{ orderStatusText(item.status) }}
                  </Tag>
                  <span :class="item.status === 'settled' ? 'muted' : 'money'">
                    ¥{{ formatCents(displayAmount(item)) }}
                    <template v-if="item.status === 'charging' || item.status === 'pending_settle'">（实时）</template>
                  </span>
                </div>
              </template>
              <template #label>
                <div class="col order-label">
                  <span>开始：{{ formatTime(item.startTime || item.createdAt) }}</span>
                  <span v-if="item.endTime">结束：{{ formatTime(item.endTime) }}</span>
                  <span v-if="item.energyWh">
                    电量 {{ formatKwh(item.energyWh) }} 度<template v-if="item.billedEnergyWh && item.billedEnergyWh !== item.energyWh">（计费 {{ formatKwh(item.billedEnergyWh) }} 度，损耗 {{ item.lossPercent ?? 0 }}%）</template>
                  </span>
                  <span v-if="item.status === 'settled'">
                    电费 ¥{{ formatCents(item.energyFeeCents) }} · 服务费 ¥{{ formatCents(item.serviceFeeCents) }}
                  </span>
                  <span v-if="item.tradeNo">流水号 {{ item.tradeNo }}</span>
                </div>
              </template>
            </Cell>
          </CellGroup>
          <Collapse v-if="item.tariffDetail?.segments?.length" class="order-collapse">
            <CollapseItem :title="`计费明细（${item.tariffDetail.segments.length} 段）`">
              <div
                v-for="(seg, index) in item.tariffDetail.segments"
                :key="index"
                class="seg-row"
              >
                <span>{{ seg.period }} · {{ seg.from }} ~ {{ seg.to }}</span>
                <span>
                  {{ formatKwh(seg.energyWh) }} 度<template v-if="seg.billedEnergyWh && seg.billedEnergyWh !== seg.energyWh"> → 计费 {{ formatKwh(seg.billedEnergyWh) }} 度</template> · ¥{{ formatCents(seg.energyFeeCents + seg.serviceFeeCents) }}
                </span>
              </div>
            </CollapseItem>
          </Collapse>
        </div>
      </div>
      <div v-if="!loading && orders.length > 0" class="muted list-foot">
        共 {{ orders.length }} 条订单
      </div>
    </PullRefresh>
  </div>
</template>

<style scoped>
.order-value {
  align-items: flex-end;
  gap: 6px;
}

.order-label {
  align-items: flex-start;
}

.list-foot {
  text-align: center;
  padding: 16px 0;
}

.order-card {
  margin-bottom: 10px;
}

.order-collapse {
  margin: 0 12px;
  border-radius: 8px;
  overflow: hidden;
}

.seg-row {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 0;
  font-size: 12px;
  color: #646566;
  border-bottom: 1px solid #f2f3f5;
}

.seg-row:last-child {
  border-bottom: none;
}
</style>
