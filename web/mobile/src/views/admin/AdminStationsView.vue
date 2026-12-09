<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import {
  Button,
  Cell,
  CellGroup,
  Empty,
  Field,
  Icon,
  Loading,
  NavBar,
  Popup,
  PullRefresh,
  Radio,
  RadioGroup,
  Search,
  Switch,
  Tag,
  showToast,
} from 'vant'
import { deviceCommandsApi } from '@/api/alerts'
import { stationApi } from '@/api/stations'
import type { Pile, PileMaintenanceStatus, Station, StationPayload, TariffPeriodInput } from '@/api/types'
import { centsToYuan, formatCents, yuanToCents } from '@/utils/format'

interface PeriodForm {
  name: string
  start: string
  end: string
  priceYuan: string
  serviceYuan: string
}

const defaultPeriods = (): PeriodForm[] => [
  { name: '峰', start: '08:00', end: '22:00', priceYuan: '1.5', serviceYuan: '0.5' },
  { name: '谷', start: '22:00', end: '08:00', priceYuan: '0.8', serviceYuan: '0.5' },
]

const stations = ref<Station[]>([])
const piles = ref<Pile[]>([])
const keywordFilter = ref('')
const loading = ref(true)
const refreshing = ref(false)

const stationOpen = ref(false)
const savingStation = ref(false)
const stationForm = reactive({
  // 场站 ID 后端是 int64，必须用 number，否则 update 请求体会 400。
  id: 0,
  name: '',
  address: '',
  areaCode: '',
  areaName: '',
  defaultStartTime: '22:00',
  startThresholdCents: '5000',
  stopThresholdCents: '2000',
  warnThresholdCents: '3000',
  settlementTimeoutHours: '24',
  tariffMode: 'flat' as 'flat' | 'tou',
  priceYuan: '1.5',
  serviceYuan: '0',
  lossPercent: '0',
  contactPhone: '',
  businessHours: '',
  lng: '0',
  lat: '0',
  freeMinutes: '0',
  minFeeYuan: '0',
  maxFeeYuan: '0',
  periods: [] as PeriodForm[],
})

const pileOpen = ref(false)
// 场站 ID 后端是 int64，必须用 number。
const pileStationId = ref<number>(0)
const savingPile = ref(false)
const savingImport = ref(false)
const pileForm = reactive({
  gunCount: '1',
  notifyEnabled: true,
  importText: '',
  ratedPowerKw: '0',
  maintenanceStatus: 'normal' as PileMaintenanceStatus,
})

const currentStation = computed(
  () => stations.value.find((item) => item.id === pileStationId.value) || null,
)
const stationPiles = computed(() =>
  piles.value.filter((pile) => pile.stationId === pileStationId.value),
)

/** 分时场站优先显示当前时段价格，其余显示默认电价 */
function currentPrice(station: Station): number {
  if (station.tariffMode === 'tou' && station.currentPriceCentsPerKwh !== undefined) {
    return station.currentPriceCentsPerKwh
  }
  return station.priceCentsPerKwh ?? 150
}

function resetStationForm(): void {
  stationForm.id = 0
  stationForm.name = ''
  stationForm.address = ''
  stationForm.areaCode = ''
  stationForm.areaName = ''
  stationForm.defaultStartTime = '22:00'
  stationForm.startThresholdCents = '5000'
  stationForm.stopThresholdCents = '2000'
  stationForm.warnThresholdCents = '3000'
  stationForm.settlementTimeoutHours = '24'
  stationForm.tariffMode = 'flat'
  stationForm.priceYuan = '1.5'
  stationForm.serviceYuan = '0'
  stationForm.lossPercent = '0'
  stationForm.contactPhone = ''
  stationForm.businessHours = ''
  stationForm.lng = '0'
  stationForm.lat = '0'
  stationForm.freeMinutes = '0'
  stationForm.minFeeYuan = '0'
  stationForm.maxFeeYuan = '0'
  stationForm.periods = defaultPeriods()
}

function openCreate(): void {
  resetStationForm()
  stationOpen.value = true
}

async function openEdit(station: Station): Promise<void> {
  stationForm.id = station.id
  stationForm.name = station.name || ''
  stationForm.address = station.address || ''
  stationForm.areaCode = station.areaCode || ''
  stationForm.areaName = station.areaName || ''
  stationForm.defaultStartTime = station.defaultStartTime || '22:00'
  stationForm.startThresholdCents = String(station.startThresholdCents ?? 5000)
  stationForm.stopThresholdCents = String(station.stopThresholdCents ?? 2000)
  stationForm.warnThresholdCents = String(station.warnThresholdCents ?? 3000)
  stationForm.settlementTimeoutHours = String(station.settlementTimeoutHours ?? 24)
  stationForm.tariffMode = station.tariffMode === 'tou' ? 'tou' : 'flat'
  stationForm.priceYuan = String(centsToYuan(station.priceCentsPerKwh ?? 150))
  stationForm.serviceYuan = String(centsToYuan(station.serviceFeeCentsPerKwh ?? 0))
  stationForm.lossPercent = String(station.lossPercent ?? 0)
  stationForm.contactPhone = station.contactPhone ?? ''
  stationForm.businessHours = station.businessHours ?? ''
  stationForm.lng = String(station.lng ?? 0)
  stationForm.lat = String(station.lat ?? 0)
  stationForm.freeMinutes = String(station.freeMinutes ?? 0)
  stationForm.minFeeYuan = String(centsToYuan(station.minFeeCents ?? 0))
  stationForm.maxFeeYuan = String(centsToYuan(station.maxFeeCents ?? 0))
  stationForm.periods = defaultPeriods()
  stationOpen.value = true
  if (stationForm.tariffMode === 'tou') {
    try {
      const cfg = await stationApi.tariffs(station.id)
      stationForm.priceYuan = String(centsToYuan(cfg.priceCentsPerKwh))
      stationForm.serviceYuan = String(centsToYuan(cfg.serviceFeeCentsPerKwh))
      stationForm.lossPercent = String(cfg.lossPercent ?? 0)
      stationForm.periods = cfg.periods.map((p) => ({
        name: p.name,
        start: p.start,
        end: p.end,
        priceYuan: String(centsToYuan(p.priceCentsPerKwh)),
        serviceYuan: String(centsToYuan(p.serviceCentsPerKwh)),
      }))
    } catch {
      // 读取失败时保留默认时段，用户仍可自行编辑后保存
    }
  }
}

const PERIOD_NAMES = ['尖', '峰', '平', '谷']

function addPeriod(): void {
  stationForm.periods.push({ name: '平', start: '', end: '', priceYuan: '1', serviceYuan: '0' })
}

function removePeriod(index: number): void {
  stationForm.periods.splice(index, 1)
}

// 云快充 V1.6 的 48 段费率只支持尖/峰/平/谷，循环选择避免输入非法名称。
function cyclePeriodName(index: number): void {
  const p = stationForm.periods[index]
  const cur = PERIOD_NAMES.indexOf(p.name)
  p.name = PERIOD_NAMES[(cur + 1) % PERIOD_NAMES.length]
}

/** 分时段必须严格覆盖全天 24 小时、无重叠无空隙（与后端校验一致） */
function validateTariffCoverage(): boolean {
  const hhmm = (s: string): number => {
    const m = /^(\d{1,2}):(\d{2})$/.exec(s.trim())
    if (!m) return -1
    const h = Number(m[1])
    const min = Number(m[2])
    if (min < 0 || min > 59) return -1
    if (h === 24 && min === 0) return 1440 // 24:00 表示当天结束
    if (h < 0 || h > 23) return -1
    return h * 60 + min
  }
  const covered = new Array<boolean>(1440).fill(false)
  for (const p of stationForm.periods) {
    const start = hhmm(p.start)
    const endRaw = hhmm(p.end)
    if (start < 0 || endRaw < 0) {
      showToast(`时段 ${p.start || '?'} - ${p.end || '?'} 的时间格式应为 HH:MM（结束可为 24:00）`)
      return false
    }
    if (start >= 1440) {
      showToast('时段开始时间不能为 24:00')
      return false
    }
    // 结束为 XX:59 时视为覆盖到该分钟结束（+1 分钟），兼容 06:59/07:00 这种相邻写法
    const end = endRaw >= 0 && endRaw % 60 === 59 ? endRaw + 1 : endRaw
    // 半小时对齐：协议 0x0A 只有 48 个半小时段，桩屏按 :00/:30 切换费率。
    // 平台侧同样按半小时槽匹配，边界不对齐会出现「桩屏价 ≠ 扣费价」的争议。
    if (start % 30 !== 0) {
      showToast(`时段 ${p.start} 的开始时间必须对齐到半小时（:00 或 :30）`)
      return false
    }
    if (end % 30 !== 0) {
      showToast(`时段 ${p.end} 的结束时间必须对齐到半小时（:00 或 :30）`)
      return false
    }
    if (Number(p.priceYuan) <= 0) {
      showToast('每个时段的电价必须大于 0')
      return false
    }
    let e = end
    if (e <= start) e += 1440
    for (let m = start; m < e; m++) {
      const idx = m >= 1440 ? m - 1440 : m
      if (covered[idx]) {
        showToast('时段之间存在重叠，请检查')
        return false
      }
      covered[idx] = true
    }
  }
  if (!covered.every(Boolean)) {
    showToast('分时段必须覆盖全天 24 小时，存在未覆盖时间段')
    return false
  }
  return true
}

function buildStationPayload(): StationPayload | null {
  const numbers = [
    Number(stationForm.startThresholdCents),
    Number(stationForm.stopThresholdCents),
    Number(stationForm.warnThresholdCents),
    Number(stationForm.settlementTimeoutHours),
  ]
  if (numbers.some((value) => !Number.isFinite(value) || value < 0)) {
    showToast('金额与超时时长需为有效数字')
    return null
  }
  if (!stationForm.name.trim()) {
    showToast('请填写场站名称')
    return null
  }
  const areaCode = stationForm.areaCode.trim()
  if (!/^\d{6}$/.test(areaCode)) {
    showToast('请填写 6 位行政区划码（如 320106，用于生成桩编号）')
    return null
  }
  const price = Number(stationForm.priceYuan)
  const service = Number(stationForm.serviceYuan)
  const loss = Number(stationForm.lossPercent)
  if (!Number.isFinite(price) || price < 0 || !Number.isFinite(service) || service < 0) {
    showToast('电价与服务费需为有效数字')
    return null
  }
  if (!Number.isFinite(loss) || loss < 0 || loss > 100) {
    showToast('损耗率需在 0 - 100 之间')
    return null
  }
  const lng = Number(stationForm.lng)
  const lat = Number(stationForm.lat)
  if (!Number.isFinite(lng) || lng < -180 || lng > 180 || !Number.isFinite(lat) || lat < -90 || lat > 90) {
    showToast('经纬度超出范围（经度 -180~180，纬度 -90~90）')
    return null
  }
  const freeMinutes = Number(stationForm.freeMinutes)
  if (!Number.isInteger(freeMinutes) || freeMinutes < 0 || freeMinutes > 1440) {
    showToast('免单时长需为 0 - 1440 的整数（分钟）')
    return null
  }
  const minFee = Number(stationForm.minFeeYuan)
  const maxFee = Number(stationForm.maxFeeYuan)
  if (!Number.isFinite(minFee) || minFee < 0 || !Number.isFinite(maxFee) || maxFee < 0) {
    showToast('起步价与封顶价需为有效数字')
    return null
  }
  if (maxFee > 0 && minFee > maxFee) {
    showToast('起步价不能高于封顶价')
    return null
  }
  let periods: TariffPeriodInput[] = []
  if (stationForm.tariffMode === 'tou') {
    if (!validateTariffCoverage()) return null
    periods = stationForm.periods.map((p) => ({
      name: p.name.trim(),
      start: p.start.trim(),
      end: p.end.trim(),
      priceCentsPerKwh: yuanToCents(p.priceYuan),
      serviceCentsPerKwh: yuanToCents(p.serviceYuan),
    }))
  }
  return {
    name: stationForm.name.trim(),
    address: stationForm.address.trim(),
    areaCode,
    areaName: stationForm.areaName.trim() || areaCode,
    defaultStartTime: stationForm.defaultStartTime.trim() || '22:00',
    startThresholdCents: numbers[0],
    stopThresholdCents: numbers[1],
    warnThresholdCents: numbers[2],
    settlementTimeoutHours: numbers[3],
    priceCentsPerKwh: yuanToCents(price),
    serviceFeeCentsPerKwh: yuanToCents(service),
    lossPercent: loss,
    tariffMode: stationForm.tariffMode,
    contactPhone: stationForm.contactPhone.trim(),
    businessHours: stationForm.businessHours.trim(),
    lng,
    lat,
    freeMinutes,
    minFeeCents: yuanToCents(stationForm.minFeeYuan),
    maxFeeCents: yuanToCents(stationForm.maxFeeYuan),
    periods,
  }
}

async function saveStation(): Promise<void> {
  const payload = buildStationPayload()
  if (!payload) return
  savingStation.value = true
  try {
    if (stationForm.id) {
      await stationApi.update(stationForm.id, payload)
      showToast({ type: 'success', message: '场站已更新' })
    } else {
      await stationApi.create(payload)
      showToast({ type: 'success', message: '场站已创建' })
    }
    stationOpen.value = false
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    savingStation.value = false
  }
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const kw = keywordFilter.value.trim()
    const [stationData, pileData] = await Promise.all([
      stationApi.list(kw || undefined),
      stationApi.piles(kw || undefined),
    ])
    stations.value = stationData || []
    piles.value = pileData || []
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

function openPiles(station: Station): void {
  pileStationId.value = station.id
  pileForm.gunCount = '1'
  pileForm.notifyEnabled = true
  pileForm.ratedPowerKw = '0'
  pileForm.maintenanceStatus = 'normal'
  pileOpen.value = true
}

async function createPile(): Promise<void> {
  const gunCount = Number(pileForm.gunCount)
  if (!Number.isInteger(gunCount) || gunCount <= 0 || gunCount > 32) {
    showToast('请填写有效枪数（1-32）')
    return
  }
  const ratedPowerKw = Number(pileForm.ratedPowerKw)
  if (!Number.isFinite(ratedPowerKw) || ratedPowerKw < 0 || ratedPowerKw > 1000) {
    showToast('额定功率需在 0~1000 kW 之间')
    return
  }
  savingPile.value = true
  try {
    await stationApi.createPile({
      stationId: pileStationId.value,
      gunCount,
      notifyEnabled: pileForm.notifyEnabled,
      ratedPowerKw,
      maintenanceStatus: pileForm.maintenanceStatus as PileMaintenanceStatus,
    })
    showToast({ type: 'success', message: '充电桩已创建，编号自动生成' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    savingPile.value = false
  }
}

/** 设备连通状态：由设备心跳自动维护，运营侧只读 */
function pileDeviceStatusText(status?: string): string {
  if (status === 'online') return '在线'
  if (status === 'offline') return '离线'
  if (status === 'pending') return '未接入'
  return status || '未知'
}

/** 运维状态（人工标记），取值必须与后端 piles.maintenance_status 一致 */
function pileMaintenanceText(status?: string): string {
  if (status === 'fault') return '故障'
  if (status === 'maintenance') return '检修中'
  return '正常'
}

/** 桩的副标题：枪数 + 额定功率 + 固件版本 + 故障次数 */
function pileLabel(pile: Pile): string {
  const parts: string[] = [`枪数 ${pile.gunCount ?? '-'}`]
  if (pile.ratedPowerKw) parts.push(`${pile.ratedPowerKw} kW`)
  if (pile.firmwareVersion) parts.push(`固件 ${pile.firmwareVersion}`)
  if (pile.faultCount) parts.push(`故障 ${pile.faultCount} 次`)
  if (pile.faultNote) parts.push(pile.faultNote)
  return parts.join(' · ')
}

/** 标记桩的运维状态：正常 / 故障 / 检修中 */
async function setPileMaintenance(pile: Pile, value: string): Promise<void> {
  try {
    await stationApi.updatePileMaintenance(pile.id, value as PileMaintenanceStatus)
    pile.maintenanceStatus = value as PileMaintenanceStatus
    showToast({ type: 'success', message: `已标记为${pileMaintenanceText(value)}` })
  } catch {
    // 统一由 request.ts 提示
  }
}

/** 启用/停用：仅影响是否接受新的充电启动，与设备在线状态无关 */
async function togglePileEnabled(pile: Pile, enabled: boolean): Promise<void> {
  try {
    await stationApi.updatePileEnabled(pile.id, enabled)
    pile.enabled = enabled
    showToast({ type: 'success', message: enabled ? '已启用该充电桩' : '已停用该充电桩' })
  } catch {
    // 统一由 request.ts 提示
  }
}

async function togglePileNotify(pile: Pile, value: boolean): Promise<void> {
  try {
    await stationApi.updatePileNotify(pile.id, value)
    pile.notifyEnabled = value
    showToast({ type: 'success', message: value ? '已开启邮件通知' : '已关闭邮件通知' })
  } catch {
    // 统一由 request.ts 提示
  }
}

/** 远程指令：REBOOT = 远程重启，PARAM = 下发计费模型 */
async function sendCommand(pile: Pile, command: 'REBOOT' | 'PARAM'): Promise<void> {
  try {
    const res = await deviceCommandsApi.send(pile.id, command)
    showToast({ type: 'success', message: res.message })
  } catch {
    // 统一由 request.ts 提示
  }
}

/** 删除桩：后端会拒绝删除仍有充电订单的桩 */
async function removePile(pile: Pile): Promise<void> {
  try {
    await stationApi.removePile(pile.id)
    showToast({ type: 'success', message: '充电桩已删除' })
    await load()
  } catch {
    // 统一由 request.ts 提示
  }
}

/** 批量导入：纯文本，每行「桩编号,枪数」，桩编号可留空由平台自动生成 */
async function importPiles(): Promise<void> {
  const text = pileForm.importText.trim()
  if (!text) {
    showToast('请粘贴要导入的内容')
    return
  }
  savingImport.value = true
  try {
    const res = await stationApi.importPiles({ stationId: pileStationId.value, text })
    const okCount = res.created?.length ?? 0
    const failCount = res.failed?.length ?? 0
    if (failCount > 0) {
      showToast(`导入完成：成功 ${okCount} 根，失败 ${failCount} 根`)
    } else {
      showToast({ type: 'success', message: `导入成功 ${okCount} 根` })
    }
    pileForm.importText = ''
    await load()
  } catch {
    // 统一由 request.ts 提示
  } finally {
    savingImport.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="场站管理">
      <template #right>
        <Icon name="plus" size="20" @click="openCreate" />
      </template>
    </NavBar>

    <div class="search-bar">
      <Search
        v-model="keywordFilter"
        placeholder="搜索场站 / 桩编号 / 租户"
        show-action
        @search="load"
        @clear="load"
      >
        <template #action>
          <div @click="load">搜索</div>
        </template>
      </Search>
    </div>

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading">
        <Loading type="spinner" />
      </div>
      <Empty v-else-if="stations.length === 0" image="search" description="暂无场站" />
      <CellGroup v-else inset>
        <Cell
          v-for="station in stations"
          :key="station.id"
          :title="station.name"
          :label="station.address || '暂无地址'"
        >
          <template #value>
            <div class="col station-value">
              <span class="muted">
                {{ station.tariffMode === 'tou' ? '分时' : '单一' }} ¥{{ centsToYuan(currentPrice(station)).toFixed(2) }}/度<template v-if="station.tariffMode === 'tou'">（{{ station.currentPeriodName || '当前' }}）</template>
              </span>
              <span class="muted">损耗 {{ station.lossPercent ?? 0 }}%</span>
              <span class="muted">默认 {{ station.defaultStartTime || '--' }} 启动</span>
            </div>
          </template>
          <template #right-icon>
            <div class="station-actions">
              <Button size="mini" plain type="primary" @click="openEdit(station)">编辑</Button>
              <Button size="mini" plain type="primary" @click="openPiles(station)">桩管理</Button>
            </div>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>

    <Popup v-model:show="stationOpen" position="bottom" round>
      <div class="popup-title">{{ stationForm.id ? '编辑场站' : '新建场站' }}</div>
      <div class="popup-form">
        <Field v-model="stationForm.name" label="名称" placeholder="请输入场站名称" />
        <Field v-model="stationForm.areaCode" label="区划码" type="digit" maxlength="6" placeholder="6位，如 320106" />
        <Field v-model="stationForm.areaName" label="所在地区" placeholder="如 安徽省 / 合肥市 / 蜀山区" />
        <div class="muted" style="padding: 0 16px 8px; font-size: 12px">区划码是桩编号前缀，六位数字，可在 PC 管理端按地址自动选择</div>
        <Field v-model="stationForm.address" label="详细地址" placeholder="街道、门牌号等" />
        <Field v-model="stationForm.defaultStartTime" label="启动时刻" placeholder="22:00" />
        <Field v-model="stationForm.startThresholdCents" label="启动门槛(分)" type="digit" />
        <Field v-model="stationForm.stopThresholdCents" label="断电门槛(分)" type="digit" />
        <Field v-model="stationForm.warnThresholdCents" label="预警门槛(分)" type="digit" />
        <Field v-model="stationForm.settlementTimeoutHours" label="结算超时(小时)" type="digit" />
        <Field v-model="stationForm.contactPhone" label="联系电话" placeholder="如 400-123-4567" />
        <Field v-model="stationForm.businessHours" label="营业时间" placeholder="如 08:00-22:00，留空为全天" />
        <Field v-model="stationForm.lng" label="经度" type="number" placeholder="0 表示未配置" />
        <Field v-model="stationForm.lat" label="纬度" type="number" placeholder="0 表示未配置" />

        <div class="section-title">充电资费</div>
        <Cell title="计费模式" label="分时电价需覆盖全天 24 小时">
          <template #right-icon>
            <RadioGroup v-model="stationForm.tariffMode" direction="horizontal">
              <Radio name="flat">单一</Radio>
              <Radio name="tou">分时</Radio>
            </RadioGroup>
          </template>
        </Cell>
        <Field
          v-model="stationForm.priceYuan"
          :label="stationForm.tariffMode === 'tou' ? '默认电价(元/度)' : '电价(元/度)'"
          type="number"
        />
        <Field
          v-model="stationForm.serviceYuan"
          :label="stationForm.tariffMode === 'tou' ? '默认服务费(元/度)' : '服务费(元/度)'"
          type="number"
        />
        <Field v-model="stationForm.lossPercent" label="损耗率(%)" type="number" placeholder="0" />
        <div class="muted tariff-hint">
          计费电量 = 表计电量 × (1 + 损耗率)，电费与服务费均按计费电量计算。
        </div>

        <div class="section-title">计费规则</div>
        <Field v-model="stationForm.freeMinutes" label="免单时长(分钟)" type="digit" placeholder="0" />
        <Field v-model="stationForm.minFeeYuan" label="起步价(元)" type="number" placeholder="0" />
        <Field v-model="stationForm.maxFeeYuan" label="封顶价(元)" type="number" placeholder="0" />
        <div class="muted tariff-hint">
          这三项只作用于电费（服务费不参与），启动充电时随费率一起冻结。生效顺序：免单折减 → 起步价抬底 → 封顶封顶。
        </div>
        <template v-if="stationForm.tariffMode === 'tou'">
          <div class="muted tariff-hint">
            分时按各时段分别计费；时段必须覆盖全天、不可重叠或留空。默认电价仅用于无上报轨迹的兜底。
          </div>
          <div v-for="(p, index) in stationForm.periods" :key="index" class="period-card">
            <div class="period-head">
              <span>时段 {{ index + 1 }}</span>
              <Button size="mini" plain type="danger" @click="removePeriod(index)">删除</Button>
            </div>
            <Cell title="时段名称" :value="p.name || '点击选择'" is-link @click="cyclePeriodName(index)" />
            <Field v-model="p.start" label="开始" placeholder="08:00" />
            <Field v-model="p.end" label="结束" placeholder="22:00" />
            <Field v-model="p.priceYuan" label="电费(元/度)" type="number" />
            <Field v-model="p.serviceYuan" label="服务费(元/度)" type="number" />
          </div>
          <div class="period-add">
            <Button size="small" block plain type="primary" @click="addPeriod">+ 添加时段</Button>
          </div>
        </template>
      </div>
      <div class="form-actions">
        <Button block @click="stationOpen = false">取消</Button>
        <Button block type="primary" :loading="savingStation" @click="saveStation">保存</Button>
      </div>
    </Popup>

    <Popup v-model:show="pileOpen" position="bottom" round>
      <div class="popup-title">桩管理 · {{ currentStation?.name || '' }}</div>
      <div class="pile-area">
        <div class="section-title">新增充电桩</div>
        <Field v-model="pileForm.gunCount" label="枪数量" type="digit" placeholder="1" />
        <div class="muted" style="padding: 0 16px 8px; font-size: 12px">桩编号按云快充标准生成 14 位（6 位区划码 + 8 位流水），每把枪 16 位；设备按桩编号接入，无需密钥</div>
        <Field v-model="pileForm.ratedPowerKw" label="额定功率" type="digit" placeholder="0" />
        <div class="muted" style="padding: 0 16px 8px; font-size: 12px">单位 kW，填 0 表示未登记；仅用于展示与时长预估，不参与计费</div>
        <Cell title="邮件通知" label="关闭后本桩充电事件不发邮件">
          <template #right-icon>
            <Switch v-model="pileForm.notifyEnabled" size="22px" />
          </template>
        </Cell>
        <Cell title="运维状态" label="标记为故障/检修后，该桩拒绝新的充电启动与新预约">
          <template #right-icon>
            <RadioGroup v-model="pileForm.maintenanceStatus" direction="horizontal">
              <Radio name="normal">正常</Radio>
              <Radio name="fault">故障</Radio>
              <Radio name="maintenance">检修</Radio>
            </RadioGroup>
          </template>
        </Cell>
        <div class="pile-actions">
          <Button block type="primary" :loading="savingPile" @click="createPile">添加桩</Button>
        </div>

        <div class="section-title">批量导入</div>
        <div class="muted" style="padding: 0 16px 8px; font-size: 12px">
          每行一条，用逗号分隔「桩编号,枪数,额定功率」；桩编号可留空由平台自动生成，枪数留空默认 1。以 # 开头的行会被忽略。
        </div>
        <div style="padding: 0 16px">
          <Field
            v-model="pileForm.importText"
            type="textarea"
            rows="3"
            autosize
            placeholder="32068400000001,2&#10;32068400000002"
          />
        </div>
        <div class="pile-actions">
          <Button block :loading="savingImport" @click="importPiles">导入</Button>
        </div>

        <div class="section-title">已有充电桩</div>
        <Empty
          v-if="stationPiles.length === 0"
          image="search"
          description="暂无充电桩"
        />
        <CellGroup v-else inset>
          <Cell
            v-for="pile in stationPiles"
            :key="pile.id"
            :title="`设备 ${pile.deviceNo || pile.id}`"
            :label="pileLabel(pile)"
          >
            <template #value>
              <div class="col" style="align-items: flex-end; gap: 6px">
                <Tag size="medium" type="default">{{ pileDeviceStatusText(pile.status) }}</Tag>
                <Tag
                  v-if="pile.maintenanceStatus && pile.maintenanceStatus !== 'normal'"
                  size="medium"
                  :type="pile.maintenanceStatus === 'fault' ? 'danger' : 'warning'"
                >
                  {{ pileMaintenanceText(pile.maintenanceStatus) }}
                </Tag>
                <Tag v-if="pile.health !== undefined && pile.health < 60" size="medium" type="warning">
                  健康 {{ pile.health }}
                </Tag>
                <div class="muted" style="font-size: 12px">邮件通知</div>
                <Switch
                  :model-value="pile.notifyEnabled !== false"
                  size="20px"
                  @change="(v: boolean) => togglePileNotify(pile, v)"
                />
              </div>
            </template>
          </Cell>
          <Cell
            v-for="pile in stationPiles"
            :key="`${pile.id}-maint`"
            title="运维状态"
            :label="`人工标记：${pileMaintenanceText(pile.maintenanceStatus)}；标记为故障/检修后拒绝新的充电启动`"
          >
            <template #right-icon>
              <RadioGroup
                :model-value="pile.maintenanceStatus || 'normal'"
                direction="horizontal"
                @change="(v: string) => setPileMaintenance(pile, v)"
              >
                <Radio name="normal">正常</Radio>
                <Radio name="fault">故障</Radio>
                <Radio name="maintenance">检修</Radio>
              </RadioGroup>
            </template>
          </Cell>
          <Cell v-for="pile in stationPiles" :key="`${pile.id}-op`" title="启用充电">
            <template #label>
              <div class="muted" style="font-size: 12px">
                停用后该桩不再接受新的充电启动，不影响设备心跳上报
              </div>
            </template>
            <template #right-icon>
              <Switch
                :model-value="pile.enabled !== false"
                size="20px"
                @change="(v: boolean) => togglePileEnabled(pile, v)"
              />
            </template>
          </Cell>
          <Cell v-for="pile in stationPiles" :key="`${pile.id}-cmd`" title="远程指令">
            <template #label>
              <div class="muted" style="font-size: 12px">
                远程重启 / 下发计费模型；桩离线时指令会排队，10 分钟内有效
              </div>
            </template>
            <template #right-icon>
              <div class="row" style="gap: 6px">
                <Button size="mini" plain type="primary" @click="sendCommand(pile, 'REBOOT')">重启</Button>
                <Button size="mini" plain type="primary" @click="sendCommand(pile, 'PARAM')">计费模型</Button>
                <Button size="mini" plain type="danger" @click="removePile(pile)">删除</Button>
              </div>
            </template>
          </Cell>
        </CellGroup>
      </div>
      <div class="popup-foot">
        <Button block @click="pileOpen = false">关闭</Button>
      </div>
    </Popup>
  </div>
</template>

<style scoped>
.search-bar {
  padding: 10px 12px 2px;
}

.station-value {
  align-items: flex-end;
  gap: 4px;
}

.station-actions {
  display: flex;
  gap: 6px;
}

.popup-title {
  padding: 16px;
  font-size: 15px;
  font-weight: 600;
  text-align: center;
}

.popup-form,
.pile-area {
  max-height: 58vh;
  overflow-y: auto;
}

.pile-actions {
  padding: 12px 16px;
}

.popup-foot,
.form-actions {
  padding-bottom: calc(16px + env(safe-area-inset-bottom));
}

.section-title {
  padding: 14px 16px 6px;
  font-size: 13px;
  font-weight: 600;
  color: #1989fa;
}

.tariff-hint {
  padding: 0 16px 10px;
  font-size: 12px;
  line-height: 1.6;
}

.period-card {
  margin: 8px 12px;
  padding: 6px 0;
  border: 1px solid #ebedf0;
  border-radius: 8px;
  background: #fafafa;
}

.period-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 12px 8px;
  font-size: 13px;
  font-weight: 500;
}

.period-add {
  padding: 4px 16px 12px;
}
</style>
