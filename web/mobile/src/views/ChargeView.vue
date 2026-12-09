<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import {
  Button,
  Cell,
  CellGroup,
  Loading,
  NavBar,
  Popup,
  Radio,
  RadioGroup,
  Tag,
  showConfirmDialog,
  showToast,
} from 'vant'
import { chargeApi, type GunByToken } from '@/api/charge'
import { orderApi } from '@/api/orders'
import { reservationApi } from '@/api/reservations'
import { stationApi } from '@/api/stations'
import type { Gun, Order, Station } from '@/api/types'
import {
  formatCents,
  formatTime,
  gunStatusText,
  gunStatusType,
  orderStatusText,
  orderStatusType,
} from '@/utils/format'

interface GunOption {
  id: number
  label: string
  stationName: string
  status: string
}

const route = useRoute()
const stations = ref<Station[]>([])
const orders = ref<Order[]>([])
// 枪 ID 后端是 int64（JSON number），此处必须是 number，
// 否则请求体里的 gunId 是字符串，服务端 decodeJSON 会直接返回 400。
const selectedGunId = ref<number>(Number(route.query.gunId ?? 0) || 0)
const gunPopup = ref(false)
const loading = ref(false)
const acting = ref(false)

// 扫码模式：URL 带 token 时按令牌定位枪并锁定展示
const scanToken = computed(() => (typeof route.query.token === 'string' ? route.query.token : ''))
const scannedGun = ref<GunByToken | null>(null)
const scanError = ref('')
const isScanMode = computed(() => scanToken.value.length > 0)

// 选枪列表：后端场站列表不返回 guns，需按场站逐个拉取。
// 之前依赖 station.guns/station.piles，导致 gunOptions 恒为空、
// 用户无法手动选枪，只能扫码进入。
const stationGuns = ref<Record<number, Gun[]>>({})

const gunOptions = computed<GunOption[]>(() =>
  stations.value.flatMap((station) => {
    const guns = stationGuns.value[station.id] || []
    return guns.map((gun) => ({
      id: gun.id,
      label: `枪 ${String(gun.gunNo ?? gun.no ?? gun.name ?? gun.id).slice(0, 12)}`,
      stationName: station.name,
      status: gun.status,
    }))
  }),
)

const selectedGun = computed(
  () => gunOptions.value.find((item) => item.id === selectedGunId.value) || null,
)

// 展示面板用的订单：充电中 + 待结算。
// 用户点「停止充电」后订单转 pending_settle，但钱已经实时扣了、
// 桩端终值可能还没上报，此刻用户仍需要看到「已花了多少钱」。
// 早期只筛 charging，停止瞬间整块金额面板消失，用户以为钱没了。
const activeOrders = computed(() =>
  orders.value.filter((item) => item.status === 'charging' || item.status === 'pending_settle'),
)
const chargingOrder = computed<Order | null>(() => {
  return selectedGunId.value
    ? activeOrders.value.find((item) => item.gunId === selectedGunId.value) || null
    : activeOrders.value[0] || null
})

// 只有真正在充电（charging）的订单才能被停止；pending_settle 已停止，不能再点停止。
const stoppableOrder = computed<Order | null>(() => {
  const order = chargingOrder.value
  return order && order.status === 'charging' ? order : null
})

// 实时金额：充电中取「按当前电量算出的实时预估账单」，
// 结算后该字段等于最终账单，与 amountCents 一致。
const liveAmountCents = computed<number>(() => {
  const order = chargingOrder.value
  if (!order) return 0
  return order.liveAmountCents ?? order.amountCents ?? 0
})

// 已充电量（度）。energyWh 由桩端 0x13 遥测实时刷新。
const liveEnergyKwh = computed<number>(() => (chargingOrder.value?.energyWh ?? 0) / 1000)

// 钱包可用余额（实时）。
const liveAvailableCents = ref<number | null>(null)

// ── 轮询 ──────────────────────────────────────────────────────
//
// 商业充电桩的用户端在充电过程中实时显示「已经花了多少钱」，
// 这个数字来自服务端的实时扣减，必须轮询才能拿到。
//
// 节奏：有充电中的订单时 5 秒一次（用户盯着看，要跟得上桩端遥测），
// 没有订单时 15 秒一次（只是守着页面，省电）。
const POLL_FAST = 5000
const POLL_SLOW = 15000
let pollTimer: number | null = null
let pollDelay = POLL_SLOW
// 轮询代数：每次停止（含组件卸载）都自增。
// 请求在途时卸载 → stopPolling 只能清掉已建的 timer，
// 请求返回后若没有这个代际校验，schedulePolling 会重新挂上定时器，
// 页面都销毁了还在后台每 5 秒打接口。
let pollGeneration = 0

function clearTimer(): void {
  if (pollTimer !== null) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

function stopPolling(): void {
  pollGeneration++
  clearTimer()
}

function schedulePolling(): void {
  clearTimer()
  const generation = pollGeneration
  pollTimer = window.setTimeout(async () => {
    await pollCharging()
    // 只有代际没变才续接：请求在途时若组件卸载（stopPolling 递增代际），
    // 这里就不再挂下一轮，避免页面销毁后仍在后台轮询。
    if (generation === pollGeneration) {
      schedulePolling()
    }
  }, pollDelay)
}

async function pollCharging(): Promise<void> {
  // 页面切到后台时停轮询：省电，也避免后台标签页堆积请求。
  if (typeof document !== 'undefined' && document.hidden) {
    pollDelay = POLL_SLOW
    return
  }
  try {
    const data = await orderApi.charging()
    const list = data?.orders ?? []
    // 只替换充电中的订单，历史订单保持原样。
    const history = orders.value.filter((item) => item.status !== 'charging')
    orders.value = [...list, ...history]
    liveAvailableCents.value = data?.availableCents ?? null
    pollDelay = list.length > 0 ? POLL_FAST : POLL_SLOW
  } catch {
    // 轮询失败不打扰用户（request.ts 已用静默模式），
    // 下一轮继续；间隔放慢一点，避免弱网下持续打接口。
    pollDelay = POLL_SLOW
  }
}

watch(
  () => route.query.gunId,
  (value) => {
    if (typeof value === 'string') selectedGunId.value = Number(value) || 0
  },
)

function onGunChange(value: unknown): void {
  selectedGunId.value = Number(value ?? 0) || 0
  gunPopup.value = false
}

async function load(): Promise<void> {
  loading.value = true
  scanError.value = ''
  try {
    const tasks: Promise<unknown>[] = [orderApi.mine()]
    if (isScanMode.value) {
      tasks.push(
        chargeApi.gunByToken(scanToken.value)
          .then((gun) => {
            scannedGun.value = gun
            selectedGunId.value = gun.gunId
          })
          .catch((error: unknown) => {
            scannedGun.value = null
            scanError.value = error instanceof Error ? error.message : '二维码无效'
          }),
      )
    } else {
      tasks.push(
        stationApi.list().then(async (data) => {
          stations.value = data || []
          // 逐场站拉取充电枪；单站失败不影响其它场站。
          const entries = await Promise.all(
            stations.value.map(async (station) => {
              try {
                const list = await stationApi.guns(station.id)
                return [station.id, list || []] as const
              } catch {
                return [station.id, [] as Gun[]] as const
              }
            }),
          )
          stationGuns.value = Object.fromEntries(entries)
        }),
      )
    }
    const [orderData] = await Promise.all(tasks)
    orders.value = (orderData as Order[]) || []
  } finally {
    loading.value = false
  }
}

async function reserveCharge(): Promise<void> {
  if (!scannedGun.value) return
  try {
    await showConfirmDialog({
      title: '预约充电',
      message: `确认预约这把枪？启动时间为场站设定的固定时刻（当天过点自动顺延次日），用户不可修改。`,
      confirmButtonText: '确认预约',
    })
  } catch {
    return
  }
  acting.value = true
  try {
    await reservationApi.create(scannedGun.value.stationId, scannedGun.value.gunId)
    showToast({ type: 'success', message: '预约成功' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    acting.value = false
  }
}

async function startCharge(): Promise<void> {
  if (!selectedGunId.value) {
    showToast('请先选择充电枪')
    return
  }
  const gunLabel = isScanMode.value && scannedGun.value
    ? `枪 ${scannedGun.value.gunCode}`
    : (selectedGun.value?.label || '所选充电枪')
  try {
    await showConfirmDialog({
      title: '启动充电',
      message: `确认启动 ${gunLabel}？余额需达到场站启动门槛。`,
      confirmButtonText: '启动',
    })
  } catch {
    return
  }

  acting.value = true
  try {
    await chargeApi.start(selectedGunId.value)
    showToast({ type: 'success', message: '启动成功' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    acting.value = false
  }
}

async function stopCharge(): Promise<void> {
  if (!stoppableOrder.value) {
    showToast('当前没有正在充电的订单')
    return
  }
  if (!selectedGunId.value) {
    showToast('请先选择充电枪')
    return
  }
  try {
    await showConfirmDialog({
      title: '停止充电',
      message: '确认停止当前充电中的订单？',
      confirmButtonText: '停止',
    })
  } catch {
    return
  }

  acting.value = true
  try {
    await chargeApi.stop(selectedGunId.value)
    showToast({ type: 'success', message: '已停止充电' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    acting.value = false
  }
}

onMounted(async () => {
  const generation = pollGeneration
  await load()
  // load() 期间若组件已卸载（stopPolling 递增代际），不能再挂定时器 ——
  // 否则页面销毁后仍每 5 秒打一次 /my/charging，后台空转耗电。
  if (generation === pollGeneration) {
    schedulePolling()
  }
})

// 离开页面必须停掉轮询：否则定时器会一直跑，
// 用户切走页面后仍在后台请求，耗电又占服务端连接。
onUnmounted(stopPolling)
</script>

<template>
  <div class="page--plain">
    <NavBar title="充电控制" />

    <div v-if="loading" class="page-loading">
      <Loading type="spinner" />
    </div>

    <template v-else>
        <div v-if="isScanMode" class="scan-card card card--pad">
          <template v-if="scanError">
            <div class="scan-error">{{ scanError }}</div>
            <div class="muted">请确认二维码属于当前账号所在租户，或联系场站管理员。</div>
          </template>
          <template v-else-if="scannedGun">
            <div class="scan-station">{{ scannedGun.stationName }}</div>
            <div class="scan-code">{{ scannedGun.gunCode }}</div>
            <div class="scan-meta">
              <Tag :type="gunStatusType(scannedGun.status)" size="medium">{{ gunStatusText(scannedGun.status) }}</Tag>
              <span class="muted">可用余额 ¥{{ formatCents(scannedGun.balanceCents) }}</span>
              <span v-if="(scannedGun.frozenCents ?? 0) > 0" class="muted">
                （已预扣冻结 ¥{{ formatCents(scannedGun.frozenCents ?? 0) }}）
              </span>
            </div>
          </template>
        </div>
        <CellGroup v-if="!isScanMode" inset>
          <Cell title="当前充电枪" is-link @click="gunPopup = true">
          <template #label>
            <span class="muted">{{ selectedGun ? selectedGun.stationName : '请选择场站下的空闲枪' }}</span>
          </template>
          <template #value>
            <div class="row-start">
              <span>{{ selectedGun ? selectedGun.label : '未选择' }}</span>
              <Tag v-if="selectedGun" :type="gunStatusType(selectedGun.status)" size="medium">
                {{ gunStatusText(selectedGun.status) }}
              </Tag>
            </div>
          </template>
        </Cell>
      </CellGroup>

      <div class="charge-actions">
        <Button type="primary" block round :loading="acting" :disabled="!selectedGunId || !!scanError" @click="startCharge">立即启动</Button>
        <Button v-if="isScanMode" plain type="primary" block round :loading="acting" :disabled="!scannedGun || !!scanError" @click="reserveCharge">
          预约充电
        </Button>
        <Button plain type="danger" block round :disabled="!stoppableOrder" @click="stopCharge">
          停止充电
        </Button>
      </div>

      <div class="section-title">充电中订单</div>
      <CellGroup v-if="chargingOrder" inset>
        <Cell title="订单状态">
          <template #value>
            <Tag :type="orderStatusType(chargingOrder.status)" size="medium">
              {{ orderStatusText(chargingOrder.status) }}
            </Tag>
          </template>
        </Cell>
        <Cell title="开始时间" :value="formatTime(chargingOrder.startTime || chargingOrder.createdAt)" />
        <Cell title="已充电量" :value="`${liveEnergyKwh.toFixed(2)} 度`" />
        <Cell title="当前金额">
          <template #value>
            <span class="live-amount">¥{{ formatCents(liveAmountCents) }}</span>
          </template>
        </Cell>
        <Cell v-if="liveAvailableCents !== null" title="当前可用余额" :value="`¥${formatCents(liveAvailableCents)}`" />
      </CellGroup>
      <div v-else class="empty-tip">当前没有充电中的订单</div>

      <div class="card card--pad charge-tip">
        <p class="muted">充电过程中金额按电量实时扣减，「当前金额」即为已花费金额（预估值，以最终结算为准）。</p>
        <p class="muted">启动需余额 ≥ 场站启动门槛；余额低于断电门槛时自动断电并生成待结算订单。</p>
        <p class="muted">低于预警门槛会发送提醒，可在「通知记录」查看。</p>
      </div>
    </template>

    <Popup v-model:show="gunPopup" position="bottom" round>
      <div class="popup-title">选择充电枪</div>
      <RadioGroup v-model="selectedGunId" class="picker-list" @change="onGunChange">
        <Cell v-for="gun in gunOptions" :key="gun.id" clickable @click="onGunChange(gun.id)">
          <template #title>
            <Radio :name="gun.id">{{ gun.label }}</Radio>
          </template>
          <template #label>{{ gun.stationName }}</template>
          <template #value>
            <Tag :type="gunStatusType(gun.status)" size="medium">{{ gunStatusText(gun.status) }}</Tag>
          </template>
        </Cell>
      </RadioGroup>
      <div class="popup-foot">
        <Button block type="primary" @click="gunPopup = false">关闭</Button>
      </div>
    </Popup>
  </div>
</template>

<style scoped>
.scan-card {
  margin: 12px;
  text-align: center;
}
.scan-station {
  font-size: 15px;
  font-weight: 500;
  margin-bottom: 6px;
}
.scan-code {
  font-size: 20px;
  font-weight: 600;
  letter-spacing: 1px;
  margin-bottom: 12px;
  word-break: break-all;
}
.scan-meta {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 12px;
}
.scan-error {
  color: var(--van-danger-color, #ee0a24);
  font-weight: 500;
  margin-bottom: 6px;
}
.charge-actions {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px 12px;
}

.charge-tip p {
  margin: 4px 0;
  line-height: 1.5;
}

.live-amount {
  font-size: 18px;
  font-weight: 600;
  color: var(--van-primary-color, #1989fa);
}

.popup-title {
  padding: 16px;
  font-size: 15px;
  font-weight: 600;
  text-align: center;
}

.popup-foot {
  padding: 12px 16px calc(12px + env(safe-area-inset-bottom));
}

.picker-list {
  max-height: 55vh;
  overflow-y: auto;
}
</style>
