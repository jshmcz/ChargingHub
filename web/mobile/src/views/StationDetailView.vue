<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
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
import { chargeApi } from '@/api/charge'
import { reservationApi } from '@/api/reservations'
import { stationApi } from '@/api/stations'
import type { Gun, Station, StationTariffs } from '@/api/types'
import {
  centsToYuan,
  formatCents,
  formatTime,
  gunStatusText,
  gunStatusType,
} from '@/utils/format'

const route = useRoute()
const router = useRouter()
// 场站 ID 是 int64，必须转成 number 再提交，否则服务端返回 400。
const stationId = computed(() => Number(route.params.id ?? 0) || 0)

const station = ref<Station | null>(null)
const periods = ref<StationTariffs['periods']>([])
const currentPriceCents = computed(() => {
  const s = station.value
  if (!s) return 150
  if (s.tariffMode === 'tou' && s.currentPriceCentsPerKwh !== undefined) return s.currentPriceCentsPerKwh
  return s.priceCentsPerKwh ?? 150
})
const currentServiceCents = computed(() => {
  const s = station.value
  if (!s) return 0
  if (s.tariffMode === 'tou' && s.currentServiceFeeCentsPerKwh !== undefined) return s.currentServiceFeeCentsPerKwh
  return s.serviceFeeCentsPerKwh ?? 0
})
const guns = ref<Gun[]>([])
const loading = ref(true)
const refreshing = ref(false)

function gunLabel(gun: Gun): string {
  return String(gun.gunNo ?? gun.no ?? gun.name ?? gun.id).slice(0, 12)
}

function isIdle(gun: Gun): boolean {
  return ['available', 'idle', 'free'].includes(gun.status)
}

/**
 * 该枪所属桩是否被人工标记为故障/检修。
 *
 * 设备在线不代表桩能用：枪线接、计费板故障这类问题设备侧看不出来。
 * 用户端必须把这类桩显式标出来并禁用按钮 ——
 * 让用户扫到一台坏桩、启动失败再退款，体验远比提前说明糟糕。
 */
function isPileUnavailable(gun: Gun): boolean {
  const m = gun.maintenanceStatus
  return m === 'fault' || m === 'maintenance'
}

function maintenanceText(status?: string): string {
  if (status === 'fault') return '故障'
  if (status === 'maintenance') return '检修中'
  return '正常'
}

/** 桩的补充说明：桩号 + 额定功率 + 健康度 + 固件版本 */
function gunMeta(gun: Gun): string {
  const parts: string[] = []
  if (gun.deviceNo) parts.push(`桩 ${gun.deviceNo}`)
  if (gun.ratedPowerKw) parts.push(`${gun.ratedPowerKw} kW`)
  if (gun.health !== undefined && gun.health !== null) parts.push(`健康 ${gun.health}`)
  if (gun.firmwareVersion) parts.push(`固件 ${gun.firmwareVersion}`)
  return parts.join(' · ')
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const list = await stationApi.list()
    const found = list.find((item) => item.id === stationId.value) || null
    station.value = found
    periods.value = []
    if (found?.tariffMode === 'tou') {
      try {
        periods.value = (await stationApi.tariffs(stationId.value)).periods
      } catch {
        // 资费读取失败不影响充电入口
      }
    }
    const remoteGuns = await stationApi.guns(stationId.value)
    guns.value = remoteGuns.length
      ? remoteGuns
      : found?.guns || found?.piles?.flatMap((pile) => pile.guns || []) || []
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

async function handleStart(gun: Gun): Promise<void> {
  try {
    await showConfirmDialog({
      title: '立即充电',
      message: `确认启动「${gunLabel(gun)}」？需余额不低于 ¥${formatCents(
        station.value?.startThresholdCents,
      )}。`,
      confirmButtonText: '启动',
    })
  } catch {
    return
  }

  try {
    const order = await chargeApi.start(gun.id)
    showToast({ type: 'success', message: '启动成功' })
    await router.push({ path: '/charge', query: { gunId: gun.id, orderId: order.id } })
  } catch {
    // 统一由 request.ts 提示
  }
}

async function handleReserve(gun: Gun): Promise<void> {
  try {
    await showConfirmDialog({
      title: '预约充电枪',
      message: `预约「${gunLabel(gun)}」？启动时间由场站规则自动计算，当天过点自动顺延次日。`,
      confirmButtonText: '预约',
    })
  } catch {
    return
  }

  try {
    const reservation = await reservationApi.create(stationId.value, gun.id)
    showToast({
      type: 'success',
      message: `预约成功，预计 ${formatTime(reservation.startAt)} 启动`,
      duration: 2500,
    })
    await router.push('/reservations')
  } catch {
    // 统一由 request.ts 提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar :title="station?.name || '场站详情'" />

    <div v-if="loading" class="page-loading">
      <Loading type="spinner" />
    </div>

    <template v-else>
      <CellGroup inset>
        <Cell title="场站地址" :value="station?.address || '-'" />
        <Cell v-if="station?.contactPhone" title="场站电话" :value="station.contactPhone" />
        <Cell v-if="station?.businessHours" title="营业时间" :value="station.businessHours" />
        <Cell title="默认启动时间" :value="station?.defaultStartTime || '-'" />
        <Cell title="启动门槛" :value="`¥${formatCents(station?.startThresholdCents)}`" />
        <Cell title="断电 / 预警门槛" :value="`¥${formatCents(station?.stopThresholdCents)} / ¥${formatCents(station?.warnThresholdCents)}`" />
        <Cell
          v-if="(station?.preAuthCents ?? 0) > 0"
          title="启动预扣"
          :value="`¥${formatCents(station?.preAuthCents)}（充电结算后释放）`"
        />
        <Cell title="计费方式" :value="station?.tariffMode === 'tou' ? '分时电价' : '单一电价'" />
        <Cell
          title="电费 / 服务费"
          :value="`¥${centsToYuan(currentPriceCents).toFixed(2)} / ¥${centsToYuan(currentServiceCents).toFixed(2)} 元/度`"
        />
        <Cell v-if="station?.lossPercent" title="损耗率" :value="`${station.lossPercent}%`" />
        <Cell v-if="(station?.freeMinutes ?? 0) > 0" title="免单时长" :value="`前 ${station?.freeMinutes} 分钟免电费`" />
        <Cell v-if="(station?.minFeeCents ?? 0) > 0" title="起步价" :value="`¥${formatCents(station?.minFeeCents)}（电费保底）`" />
        <Cell v-if="(station?.maxFeeCents ?? 0) > 0" title="封顶价" :value="`¥${formatCents(station?.maxFeeCents)}（单笔电费上限）`" />
        <template v-if="station?.tariffMode === 'tou' && periods.length">
          <Cell
            v-for="p in periods"
            :key="p.id"
            :title="`${p.name || '时段'} ${p.start}-${p.end}`"
            :value="`¥${centsToYuan(p.priceCentsPerKwh).toFixed(2)} + ¥${centsToYuan(p.serviceCentsPerKwh).toFixed(2)} 元/度`"
          />
        </template>
      </CellGroup>

      <div class="section-title">充电枪状态</div>

      <PullRefresh v-model="refreshing" @refresh="onRefresh">
        <Empty v-if="guns.length === 0" image="search" description="该场站暂无充电枪" />
        <CellGroup v-else inset>
          <Cell v-for="gun in guns" :key="gun.id">
            <template #title>
              <div class="row-between gun-title">
                <span class="gun-name">枪 {{ gunLabel(gun) }}</span>
                <div class="row" style="gap: 6px">
                  <Tag
                    v-if="isPileUnavailable(gun)"
                    :type="gun.maintenanceStatus === 'fault' ? 'danger' : 'warning'"
                    size="medium"
                  >
                    {{ maintenanceText(gun.maintenanceStatus) }}
                  </Tag>
                  <Tag :type="gunStatusType(gun.status)" size="medium">
                    {{ gunStatusText(gun.status) }}
                  </Tag>
                </div>
              </div>
              <div v-if="gunMeta(gun)" class="muted" style="font-size: 12px">{{ gunMeta(gun) }}</div>
            </template>
            <template #value>
              <div class="gun-actions">
                <Button
                  size="small"
                  type="primary"
                  :disabled="!isIdle(gun) || isPileUnavailable(gun)"
                  @click="handleStart(gun)"
                >
                  立即充电
                </Button>
                <Button
                  size="small"
                  plain
                  type="primary"
                  :disabled="isPileUnavailable(gun)"
                  @click="handleReserve(gun)"
                >
                  预约
                </Button>
              </div>
            </template>
          </Cell>
        </CellGroup>
      </PullRefresh>

      <div class="card card--pad rule-tip">
        <div class="section-title rule-title">预约规则</div>
        <p class="muted">启动时间取场站固定时刻，用户不可修改；当天过点自动顺延次日。</p>
        <p class="muted">启动需余额 ≥ 启动门槛；充电中余额低于断电门槛将自动断电。</p>
      </div>
    </template>
  </div>
</template>

<style scoped>
.gun-title {
  width: 100%;
}

.gun-name {
  font-weight: 500;
}

.gun-actions {
  display: flex;
  gap: 8px;
}

.rule-tip {
  margin-top: 16px;
}

.rule-tip p {
  margin: 6px 0;
  line-height: 1.5;
}

.rule-title {
  margin: 0 0 8px;
}
</style>
