<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">{{ auth.isEndUser ? '我的订单' : '订单管理' }}</h2>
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
      <el-button type="success" plain :loading="exporting" @click="doExport">导出 CSV</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="940">
        <el-table-column type="expand">
          <template #default="{ row }">
            <div v-if="row.tariffDetail?.segments?.length" class="tariff-detail">
              <div class="detail-title">计费明细（{{ row.tariffDetail.segments.length }} 段）</div>
              <div v-for="(seg, i) in row.tariffDetail.segments" :key="i" class="detail-row">
                <span>{{ seg.period }} · {{ seg.from }} ~ {{ seg.to }}</span>
                <span>
                  {{ (seg.energyWh / 1000).toFixed(2) }} 度<template v-if="seg.billedEnergyWh && seg.billedEnergyWh !== seg.energyWh"> → 计费 {{ (seg.billedEnergyWh / 1000).toFixed(2) }} 度</template>
                  · ¥{{ formatCents(seg.energyFeeCents + seg.serviceFeeCents) }}
                </span>
              </div>
            </div>
            <div v-else class="text-muted text-small">无分时计费明细（统一电价或无上报轨迹）</div>
          </template>
        </el-table-column>
        <el-table-column prop="id" label="订单号" width="100" />
        <el-table-column prop="name" label="用户姓名" min-width="120" />
        <el-table-column prop="phone" label="手机号" min-width="140" />
        <el-table-column prop="stationName" label="场站" min-width="150" />
        <el-table-column prop="gunCode" label="枪编号" min-width="180" />
        <el-table-column v-if="!auth.isEndUser" prop="tradeNo" label="交易流水号" min-width="240">
          <template #default="{ row }">
            <span v-if="row.tradeNo" class="text-muted">{{ row.tradeNo }}</span>
            <span v-else class="text-muted">-</span>
          </template>
        </el-table-column>
        <el-table-column label="电量(度)" width="120">
          <template #default="{ row }">
            <div>{{ row.energyWh ? (row.energyWh / 1000).toFixed(2) : '-' }}</div>
            <div v-if="row.lossPercent && row.billedEnergyWh" class="text-muted text-small">计费 {{ (row.billedEnergyWh / 1000).toFixed(2) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="损耗" width="80">
          <template #default="{ row }">{{ row.lossPercent ? `${row.lossPercent}%` : '-' }}</template>
        </el-table-column>
        <el-table-column label="电费" width="100">
          <template #default="{ row }">{{ row.status === 'settled' ? formatCents(row.energyFeeCents) : '-' }}</template>
        </el-table-column>
        <el-table-column label="服务费" width="100">
          <template #default="{ row }">{{ row.status === 'settled' ? formatCents(row.serviceFeeCents) : '-' }}</template>
        </el-table-column>
        <el-table-column label="合计金额" min-width="120">
          <template #default="{ row }">{{ formatCents(row.amountCents) }}</template>
        </el-table-column>
        <el-table-column label="状态" width="130">
          <template #default="{ row }">
            <el-tag :type="statusTagType(row.status)">{{ statusText(row.status) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="开始时间" min-width="170">
          <template #default="{ row }">{{ formatDate(row.startTime) }}</template>
        </el-table-column>
        <el-table-column label="结束时间" min-width="170">
          <template #default="{ row }">{{ formatDate(row.endTime) }}</template>
        </el-table-column>
        <el-table-column v-if="!auth.isEndUser" label="操作" width="130" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="row.status === 'pending_settle'"
              link
              type="primary"
              @click="settle(row)"
            >
              手动结算
            </el-button>
            <span v-else class="text-muted">-</span>
          </template>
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
import { ElMessage, ElMessageBox } from 'element-plus'
import { ordersApi } from '@/api/orders'
import { reportsApi } from '@/api/reports'
import type { Order } from '@/api/types'
import { formatCents, formatDate } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const loading = ref(false)
const exporting = ref(false)
const list = ref<Order[]>([])
const keywordFilter = ref('')
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败'
}

async function load() {
  loading.value = true
  try {
    list.value = auth.isEndUser
      ? await ordersApi.my()
      : await ordersApi.list(keywordFilter.value || undefined)
    page.value = 1
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

async function doExport() {
  exporting.value = true
  try {
    await reportsApi.exportOrders()
    ElMessage.success('导出已开始，请查看浏览器下载')
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    exporting.value = false
  }
}

onMounted(load)

function statusText(status: string): string {
  const map: Record<string, string> = {
    charging: '充电中',
    pending_settle: '待结算',
    settled: '已结算',
  }
  return map[status] || status
}

function statusTagType(status: string): string {
  if (status === 'settled') return 'success'
  if (status === 'pending_settle') return 'warning'
  return 'primary'
}

async function settle(row: Order) {
  try {
    await ElMessageBox.confirm('确认按最后上报数据手动结算该订单？', '提示', { type: 'warning' })
  } catch {
    return
  }
  try {
    await ordersApi.settle(row.id)
    row.status = 'settled'
    ElMessage.success('结算成功')
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}
</script>

<style scoped>
.tariff-detail {
  padding: 8px 16px;
  background: var(--el-fill-color-light);
}
.detail-title {
  font-weight: 600;
  margin-bottom: 6px;
}
.detail-row {
  display: flex;
  justify-content: space-between;
  gap: 16px;
  padding: 3px 0;
  font-size: 13px;
  color: var(--el-text-color-regular);
}
</style>
