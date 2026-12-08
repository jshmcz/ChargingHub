<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">报表与对账</h2>
      <el-button :loading="loading" @click="load">刷新</el-button>
    </div>

    <el-card shadow="never" class="filter-card">
      <div class="filter-row">
        <span class="filter-label">统计区间</span>
        <el-date-picker
          v-model="range"
          type="daterange"
          value-format="YYYY-MM-DD"
          range-separator="至"
          start-placeholder="开始日期"
          end-placeholder="结束日期"
          clearable
        />
        <el-button type="primary" :loading="loading" @click="load">查询</el-button>
        <el-button type="success" plain :loading="exporting" @click="doExportOrders">导出订单 CSV</el-button>
        <el-button type="success" plain :loading="exporting" @click="doExportLedgers">导出流水 CSV</el-button>
        <el-button type="success" plain :loading="exporting" @click="doExportReconciliation">导出对账 CSV</el-button>
      </div>
    </el-card>

    <el-tabs v-model="tab" class="report-tabs">
      <el-tab-pane label="运营概览" name="stats">
        <div class="stats-grid" v-loading="loading">
          <el-card v-for="stat in stats" :key="stat.label" class="stat-card" shadow="never">
            <div class="text-muted">{{ stat.label }}</div>
            <div class="stat-value">{{ stat.value }}</div>
          </el-card>
        </div>
        <el-card shadow="never" class="trend-card">
          <template #header>近 30 天收入趋势</template>
          <el-table :data="trend" border size="small" max-height="320">
            <el-table-column prop="date" label="日期" min-width="120" />
            <el-table-column prop="orders" label="订单数" width="100" />
            <el-table-column label="收入(元)" min-width="120">
              <template #default="{ row }">{{ formatCents(row.revenueCents) }}</template>
            </el-table-column>
            <el-table-column label="电量(kWh)" min-width="120">
              <template #default="{ row }">{{ (row.energyWh / 1000).toFixed(2) }}</template>
            </el-table-column>
          </el-table>
        </el-card>
      </el-tab-pane>

      <el-tab-pane label="订单报表" name="orders">
        <div class="filter-row">
          <span class="filter-label">汇总维度</span>
          <el-radio-group v-model="groupBy" @change="load">
            <el-radio-button value="day">按天</el-radio-button>
            <el-radio-button value="user">按用户</el-radio-button>
            <el-radio-button value="station">按场站</el-radio-button>
          </el-radio-group>
        </div>
        <el-table :data="orderRows" border v-loading="loading" max-height="520">
          <el-table-column prop="key" :label="orderLabel" min-width="140" />
          <el-table-column prop="name" label="名称" min-width="120" />
          <el-table-column prop="phone" label="手机号" min-width="130" />
          <el-table-column prop="orders" label="订单数" width="100" />
          <el-table-column label="电量(kWh)" min-width="120">
            <template #default="{ row }">{{ (row.energyWh / 1000).toFixed(2) }}</template>
          </el-table-column>
          <el-table-column label="金额(元)" min-width="120">
            <template #default="{ row }">{{ formatCents(row.amountCents) }}</template>
          </el-table-column>
          <el-table-column label="电费(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.energyFeeCents) }}</template>
          </el-table-column>
          <el-table-column label="服务费(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.serviceFeeCents) }}</template>
          </el-table-column>
          <el-table-column prop="settledOrders" label="已结算" width="100" />
          <el-table-column prop="chargingOrders" label="充电中" width="100" />
        </el-table>
      </el-tab-pane>

      <el-tab-pane label="资金对账" name="recon">
        <el-alert
          type="info"
          show-icon
          :closable="false"
          title="对账不变量"
          description="钱包余额必须等于该用户全部流水之和（充值 - 退款 - 消费）。「差额」列不为 0，说明有余额被绕过流水直接改写，需要人工核查。"
          class="recon-alert"
        />
        <el-table :data="reconRows" border v-loading="loading" max-height="520">
          <el-table-column prop="name" label="用户姓名" min-width="120" />
          <el-table-column prop="phone" label="手机号" min-width="130" />
          <el-table-column label="充值(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.rechargeCents) }}</template>
          </el-table-column>
          <el-table-column label="退款(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.refundCents) }}</template>
          </el-table-column>
          <el-table-column label="消费(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.consumeCents) }}</template>
          </el-table-column>
          <el-table-column label="流水推导余额(元)" min-width="150">
            <template #default="{ row }">{{ formatCents(row.derivedBalanceCents) }}</template>
          </el-table-column>
          <el-table-column label="实际余额(元)" min-width="130">
            <template #default="{ row }">{{ formatCents(row.balanceCents) }}</template>
          </el-table-column>
          <el-table-column label="冻结(元)" min-width="110">
            <template #default="{ row }">{{ formatCents(row.frozenCents) }}</template>
          </el-table-column>
          <el-table-column label="差额(元)" min-width="120">
            <template #default="{ row }">
              <span :class="row.diffCents === 0 ? 'diff-ok' : 'diff-bad'">
                {{ formatCents(row.diffCents) }}
              </span>
            </template>
          </el-table-column>
        </el-table>
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { reportsApi } from '@/api/reports'
import type { OrdersReportRow, ReconciliationRow } from '@/api/reports'
import { formatCents } from '@/utils/format'

interface Stat {
  label: string
  value: string
}

const loading = ref(false)
const exporting = ref(false)
const tab = ref('stats')
const groupBy = ref<'day' | 'user' | 'station'>('day')
const range = ref<[string, string] | null>(null)

const stats = ref<Stat[]>([])
const trend = ref<Array<{ date: string; orders: number; revenueCents: number; energyWh: number }>>([])
const orderRows = ref<OrdersReportRow[]>([])
const orderLabel = ref('日期')
const reconRows = ref<ReconciliationRow[]>([])

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '加载失败'
}

function dateRange(): { from?: string; to?: string } | undefined {
  if (!range.value || range.value.length !== 2) return undefined
  return { from: range.value[0], to: range.value[1] }
}

async function load() {
  loading.value = true
  try {
    const r = dateRange()
    const s = await reportsApi.stats()
    trend.value = s.trend || []
    stats.value = [
      { label: '今日订单', value: String(s.today?.orders ?? 0) },
      { label: '今日收入', value: formatCents(s.today?.revenueCents ?? 0) },
      { label: '今日电量(kWh)', value: ((s.today?.energyWh ?? 0) / 1000).toFixed(2) },
      { label: '本月收入', value: formatCents(s.month?.revenueCents ?? 0) },
      { label: '本月电量(kWh)', value: ((s.month?.energyWh ?? 0) / 1000).toFixed(2) },
      { label: '订单总数', value: String(s.total?.orders ?? 0) },
      { label: '充电中订单', value: String(s.running?.chargingOrders ?? 0) },
      { label: '待结算订单', value: String(s.running?.pendingSettleOrders ?? 0) },
      { label: '在线桩', value: `${s.devices?.online ?? 0} / ${s.devices?.piles ?? 0}` },
      { label: '钱包总余额', value: formatCents(s.wallet?.totalBalanceCents ?? 0) },
      { label: '预扣冻结', value: formatCents(s.wallet?.frozenCents ?? 0) },
      { label: '钱包用户数', value: String(s.wallet?.userCount ?? 0) },
    ]
    const rep = await reportsApi.orders(groupBy.value, r)
    orderRows.value = rep.rows || []
    orderLabel.value = rep.label || '日期'
    const rec = await reportsApi.reconciliation(r)
    reconRows.value = rec.rows || []
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

async function doExport(kind: 'orders' | 'ledgers' | 'reconciliation') {
  exporting.value = true
  try {
    const r = dateRange()
    if (kind === 'orders') await reportsApi.exportOrders(r)
    else if (kind === 'ledgers') await reportsApi.exportLedgers(r)
    else await reportsApi.exportReconciliation(r)
    ElMessage.success('导出已开始，请查看浏览器下载')
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    exporting.value = false
  }
}

const doExportOrders = () => doExport('orders')
const doExportLedgers = () => doExport('ledgers')
const doExportReconciliation = () => doExport('reconciliation')

onMounted(load)
</script>

<style scoped>
.filter-card {
  margin-bottom: 16px;
}
.filter-row {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: center;
}
.filter-label {
  color: #606266;
  font-size: 14px;
}
.report-tabs {
  background: #fff;
  padding: 0 16px 16px;
  border-radius: 4px;
}
.trend-card {
  margin-top: 16px;
}
.recon-alert {
  margin-bottom: 12px;
}
.diff-ok {
  color: #67c23a;
}
.diff-bad {
  color: #f56c6c;
  font-weight: 600;
}
</style>
