<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">概览</h2>
      <el-button :loading="loading" @click="load">刷新</el-button>
    </div>
    <div class="stats-grid" v-loading="loading">
      <el-card v-for="stat in stats" :key="stat.label" class="stat-card" shadow="never">
        <div class="text-muted">{{ stat.label }}</div>
        <div class="stat-value">{{ stat.value }}</div>
      </el-card>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useAuthStore } from '@/stores/auth'
import { tenantsApi } from '@/api/tenants'
import { usersApi } from '@/api/users'
import { stationsApi } from '@/api/stations'
import { pilesApi } from '@/api/piles'
import { reportsApi } from '@/api/reports'
import { walletsApi } from '@/api/wallets'
import { formatCents } from '@/utils/format'

interface Stat {
  label: string
  value: string
}

const auth = useAuthStore()
const loading = ref(false)
const stats = ref<Stat[]>([])

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '加载失败'
}

async function load() {
  loading.value = true
  try {
    if (auth.isSuper) {
      const [tenants, users, s] = await Promise.all([
        tenantsApi.list(),
        usersApi.list(),
        reportsApi.stats(),
      ])
      stats.value = [
        { label: '租户总数', value: String(tenants.length) },
        { label: '用户总数', value: String(users.length) },
        { label: '今日收入', value: formatCents(s.today?.revenueCents ?? 0) },
        { label: '本月收入', value: formatCents(s.month?.revenueCents ?? 0) },
        { label: '订单总数', value: String(s.total?.orders ?? 0) },
        { label: '充电中 / 待结算', value: `${s.running?.chargingOrders ?? 0} / ${s.running?.pendingSettleOrders ?? 0}` },
        { label: '在线桩', value: `${s.devices?.online ?? 0} / ${s.devices?.piles ?? 0}` },
        { label: '钱包总余额', value: formatCents(s.wallet?.totalBalanceCents ?? 0) },
      ]
    } else if (auth.isEndUser) {
      const [wallet, s] = await Promise.all([walletsApi.my(), reportsApi.stats()])
      stats.value = [
        { label: '我的余额', value: formatCents(wallet.balanceCents) },
        { label: '预扣冻结', value: formatCents(wallet.frozenCents ?? 0) },
        { label: '可用余额', value: formatCents(wallet.availableCents ?? wallet.balanceCents) },
        { label: '我的订单', value: String(s.total?.orders ?? 0) },
        { label: '充电中', value: String(s.running?.chargingOrders ?? 0) },
        { label: '待结算', value: String(s.running?.pendingSettleOrders ?? 0) },
      ]
    } else {
      const [stations, piles, users, s] = await Promise.all([
        stationsApi.list(),
        pilesApi.list(),
        usersApi.list(),
        reportsApi.stats(),
      ])
      stats.value = [
        { label: '场站总数', value: String(stations.length) },
        { label: '充电桩总数', value: String(piles.length) },
        { label: '用户总数', value: String(users.length) },
        { label: '今日收入', value: formatCents(s.today?.revenueCents ?? 0) },
        { label: '本月收入', value: formatCents(s.month?.revenueCents ?? 0) },
        { label: '今日电量(kWh)', value: ((s.today?.energyWh ?? 0) / 1000).toFixed(2) },
        { label: '订单总数', value: String(s.total?.orders ?? 0) },
        { label: '充电中 / 待结算', value: `${s.running?.chargingOrders ?? 0} / ${s.running?.pendingSettleOrders ?? 0}` },
        { label: '在线桩', value: `${s.devices?.online ?? 0} / ${s.devices?.piles ?? 0}` },
        { label: '钱包总余额', value: formatCents(s.wallet?.totalBalanceCents ?? 0) },
        { label: '预扣冻结', value: formatCents(s.wallet?.frozenCents ?? 0) },
      ]
    }
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>
