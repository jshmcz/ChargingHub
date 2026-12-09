<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">场站管理</h2>
      <el-button v-if="auth.isStaff" type="primary" @click="openCreate">新建场站</el-button>
    </div>

    <div class="table-toolbar">
      <span class="text-muted">按场站筛选</span>
      <el-input
        v-model="keywordFilter"
        placeholder="输入场站名称 / 地址 / 地区 / 租户模糊查询"
        clearable
        style="width: 320px"
        @keyup.enter="load"
        @clear="load"
      />
      <el-button @click="load">查询</el-button>
      <el-button @click="keywordFilter = ''; load()">全部</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="1200">
        <el-table-column v-if="auth.isSuper" prop="tenantName" label="所属租户" min-width="130" />
        <el-table-column prop="name" label="名称" min-width="130" />
        <el-table-column label="所在地区" min-width="130">
          <template #default="{ row }">{{ row.areaName || '-' }}</template>
        </el-table-column>
        <el-table-column prop="address" label="地址" min-width="160" />
        <el-table-column label="计费模式" width="100">
          <template #default="{ row }">
            <el-tag :type="row.tariffMode === 'tou' ? 'warning' : 'info'" size="small">
              {{ row.tariffMode === 'tou' ? '分时' : '单一' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="电费(元/度)" width="130">
          <template #default="{ row }">
            <div>{{ centsToYuan(row.tariffMode === 'tou' && row.currentPriceCentsPerKwh !== undefined ? row.currentPriceCentsPerKwh : row.priceCentsPerKwh).toFixed(2) }}</div>
            <div v-if="row.tariffMode === 'tou'" class="text-muted text-small">当前{{ row.currentPeriodName || '默认' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="服务费(元/度)" width="130">
          <template #default="{ row }">
            <div>{{ centsToYuan(row.tariffMode === 'tou' && row.currentServiceFeeCentsPerKwh !== undefined ? row.currentServiceFeeCentsPerKwh : row.serviceFeeCentsPerKwh).toFixed(2) }}</div>
            <div v-if="row.tariffMode === 'tou'" class="text-muted text-small">当前{{ row.currentPeriodName || '默认' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="损耗率" width="80">
          <template #default="{ row }">{{ row.lossPercent ? `${row.lossPercent}%` : '-' }}</template>
        </el-table-column>
        <el-table-column label="计费规则" min-width="170">
          <template #default="{ row }">
            <div v-if="row.freeMinutes" class="text-small">免单 {{ row.freeMinutes }} 分钟</div>
            <div v-if="row.minFeeCents" class="text-small">起步 {{ centsToYuan(row.minFeeCents).toFixed(2) }} 元</div>
            <div v-if="row.maxFeeCents" class="text-small">封顶 {{ centsToYuan(row.maxFeeCents).toFixed(2) }} 元</div>
            <span v-if="!row.freeMinutes && !row.minFeeCents && !row.maxFeeCents" class="text-muted">-</span>
          </template>
        </el-table-column>
        <el-table-column label="联系方式" min-width="130">
          <template #default="{ row }">
            <div>{{ row.contactPhone || '-' }}</div>
            <div v-if="row.businessHours" class="text-muted text-small">{{ row.businessHours }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="defaultStartTime" label="默认启动" width="100" />
        <el-table-column v-if="auth.isStaff" label="操作" width="140" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" @click="removeStation(row)">删除</el-button>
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

    <el-dialog v-model="dialogVisible" :title="editing ? '编辑场站' : '新建场站'" width="720px">
      <el-form ref="formRef" :model="form" :rules="rules" label-width="120px">
        <el-row :gutter="16">
          <el-col v-if="auth.isSuper && !editing" :xs="24" :sm="12">
            <el-form-item label="所属租户" prop="tenantId">
              <el-select v-model="form.tenantId" style="width: 100%" filterable placeholder="选择租户">
                <el-option v-for="t in tenants" :key="t.id" :label="t.name" :value="t.id" />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="场站名称" prop="name">
              <el-input v-model="form.name" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="所在地区" prop="areaCodes">
              <el-cascader
                v-model="form.areaCodes"
                :options="areaOptions"
                :props="{ expandTrigger: 'hover' }"
                placeholder="选择省 / 市 / 区县"
                style="width: 100%"
                clearable
                filterable
              />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="详细地址" prop="address">
              <el-input v-model="form.address" placeholder="街道、门牌号等" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="默认启动时刻" prop="defaultStartTime">
              <el-input v-model="form.defaultStartTime" placeholder="如 22:00" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="结算超时(小时)" prop="settlementTimeoutHours">
              <el-input-number v-model="form.settlementTimeoutHours" :min="1" :max="720" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="启动门槛(元)">
              <el-input-number v-model="form.startYuan" :min="0" :precision="2" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="断电门槛(元)">
              <el-input-number v-model="form.stopYuan" :min="0" :precision="2" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="预警门槛(元)">
              <el-input-number v-model="form.warnYuan" :min="0" :precision="2" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="启动预扣(元)">
              <el-input-number v-model="form.preAuthYuan" :min="0" :max="100000" :precision="2" style="width: 100%" />
              <div class="form-hint">启动充电时从用户余额冻结的金额；0 = 不预扣</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="最大透支(元)">
              <el-input-number v-model="form.maxOverdraftYuan" :min="0" :max="100000" :precision="2" style="width: 100%" />
              <div class="form-hint">本场站允许的余额透支上限；0 = 用系统默认 200 元</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="场站联系电话">
              <el-input v-model="form.contactPhone" placeholder="如 400-123-4567" />
              <div class="form-hint">展示给用户，用于场站求助</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="营业时间">
              <el-input v-model="form.businessHours" placeholder="如 00:00-24:00 或 08:00-22:00" />
              <div class="form-hint">展示给用户；留空表示全天开放</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="经度">
              <el-input-number v-model="form.lng" :min="-180" :max="180" :precision="6" :controls="false" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="纬度">
              <el-input-number v-model="form.lat" :min="-90" :max="90" :precision="6" :controls="false" style="width: 100%" />
              <div class="form-hint">用于地图定位与「按距离排序」；经纬度均为 0 表示未配置</div>
            </el-form-item>
          </el-col>
        </el-row>

        <el-divider content-position="left">计费规则</el-divider>
        <el-row :gutter="16">
          <el-col :xs="24" :sm="12">
            <el-form-item label="免单时长(分钟)">
              <el-input-number v-model="form.freeMinutes" :min="0" :max="1440" style="width: 100%" />
              <div class="form-hint">订单前 N 分钟免电费；0 = 不免单</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="起步价(元)">
              <el-input-number v-model="form.minFeeYuan" :min="0" :max="10000" :precision="2" style="width: 100%" />
              <div class="form-hint">电费低于此值按此值收取；0 = 不启用</div>
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item label="封顶价(元)">
              <el-input-number v-model="form.maxFeeYuan" :min="0" :max="10000" :precision="2" style="width: 100%" />
              <div class="form-hint">单笔订单电费上限；0 = 不封顶</div>
            </el-form-item>
          </el-col>
        </el-row>
        <div class="tariff-hint">
          这三项规则只作用于电费（服务费按度收取，不参与），并在用户启动充电时随费率一起冻结 —— 充电期间修改不影响已开始的订单。
          生效顺序：免单折减 → 起步价抬底 → 封顶封顶。
        </div>

        <el-divider content-position="left">充电资费</el-divider>
        <el-row :gutter="16">
          <el-col :xs="24" :sm="12">
            <el-form-item label="计费模式">
              <el-radio-group v-model="form.tariffMode">
                <el-radio-button value="flat">单一电价</el-radio-button>
                <el-radio-button value="tou">分时电价</el-radio-button>
              </el-radio-group>
            </el-form-item>
          </el-col>
        </el-row>
        <el-row :gutter="16">
          <el-col :xs="24" :sm="12">
            <el-form-item :label="form.tariffMode === 'tou' ? '默认电价(元/度)' : '电价(元/度)'">
              <el-input-number v-model="form.priceYuan" :min="0" :precision="2" :step="0.1" style="width: 100%" />
            </el-form-item>
          </el-col>
          <el-col :xs="24" :sm="12">
            <el-form-item :label="form.tariffMode === 'tou' ? '默认服务费(元/度)' : '服务费(元/度)'">
              <el-input-number v-model="form.serviceYuan" :min="0" :precision="2" :step="0.1" style="width: 100%" />
            </el-form-item>
          </el-col>
        </el-row>

        <el-row :gutter="16">
          <el-col :xs="24" :sm="12">
            <el-form-item label="损耗率(%)">
              <el-input-number v-model="form.lossPercent" :min="0" :max="100" :precision="1" :step="1" style="width: 100%" />
            </el-form-item>
            <div class="tariff-hint">计费电量 = 表计电量 × (1 + 损耗率)，电费与服务费均按计费电量计算。</div>
          </el-col>
        </el-row>

        <template v-if="form.tariffMode === 'tou'">
          <div class="tariff-hint">
            分时模式按各时段电价分别计费；时间必须覆盖全天 24 小时、不可重叠或留空。默认电价用于极少数无轨迹的兜底。
          </div>
          <el-table :data="form.periods" border size="small" min-width="600">
            <el-table-column label="时段名称" min-width="110">
              <template #default="{ row }">
                <el-select v-model="row.name" placeholder="选择" style="width: 100%">
                  <el-option label="峰" value="峰" />
                  <el-option label="平" value="平" />
                  <el-option label="谷" value="谷" />
                  <el-option label="尖" value="尖" />
                </el-select>
              </template>
            </el-table-column>
            <el-table-column label="开始" width="110">
              <template #default="{ row }"><el-input v-model="row.start" placeholder="08:00" /></template>
            </el-table-column>
            <el-table-column label="结束" width="110">
              <template #default="{ row }"><el-input v-model="row.end" placeholder="22:00" /></template>
            </el-table-column>
            <el-table-column label="电费(元/度)" width="130">
              <template #default="{ row }"><el-input-number v-model="row.priceYuan" :min="0" :precision="2" :controls="false" style="width: 100%" /></template>
            </el-table-column>
            <el-table-column label="服务费(元/度)" width="135">
              <template #default="{ row }"><el-input-number v-model="row.serviceYuan" :min="0" :precision="2" :controls="false" style="width: 100%" /></template>
            </el-table-column>
            <el-table-column label="操作" width="70" fixed="right">
              <template #default="{ $index }">
                <el-button link type="danger" @click="removePeriod($index)">删除</el-button>
              </template>
            </el-table-column>
          </el-table>
          <el-button size="small" style="margin-top: 10px" @click="addPeriod">+ 添加时段</el-button>
          <div v-if="tariffError" class="tariff-error">{{ tariffError }}</div>
        </template>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="dialogVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="save">保存</el-button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { stationsApi } from '@/api/stations'
import { tenantsApi } from '@/api/tenants'
import type { StationInput, TariffPeriodInput } from '@/api/stations'
import type { Station } from '@/api/types'
import { centsToYuan, formatCents, yuanToCents } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'
import { errorText } from '@/utils/error'

interface AreaNode { value: string; label: string; children?: AreaNode[] }
interface PeriodForm { name: string; start: string; end: string; priceYuan: number; serviceYuan: number }
const auth = useAuthStore()
const loading = ref(false)
const list = ref<Station[]>([])
const tenants = ref<{ id: number; name: string }[]>([])
const areaOptions = ref<AreaNode[]>([])
const keywordFilter = ref('')
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)


async function load() {
  loading.value = true
  try {
    list.value = await stationsApi.list(keywordFilter.value || undefined)
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  fetch('/areas.json').then((r) => r.json()).then((d) => { areaOptions.value = d }).catch((e) => ElMessage.error('行政区划数据加载失败：' + errorText(e)))
  if (auth.isSuper) {
    tenantsApi.list().then((rows) => { tenants.value = rows }).catch((e) => ElMessage.error('租户列表加载失败：' + errorText(e)))
  }
})

function resolveArea(codes: string[]): { code: string; name: string } {
  if (!codes.length) return { code: '', name: '' }
  let nodes = areaOptions.value
  const labels: string[] = []
  for (const code of codes) {
    const hit = nodes.find((n) => n.value === code)
    if (!hit) break
    labels.push(hit.label)
    nodes = hit.children || []
  }
  return { code: codes[codes.length - 1], name: labels.join(' / ') }
}

function areaCodesFromCode(code: string): string[] {
  if (!code) return []
  const path: string[] = []
  function walk(nodes: AreaNode[], trail: string[]): boolean {
    for (const n of nodes) {
      const next = [...trail, n.value]
      if (n.value === code) { path.push(...next); return true }
      if (n.children && walk(n.children, next)) return true
    }
    return false
  }
  walk(areaOptions.value, [])
  return path
}

const dialogVisible = ref(false)
const editing = ref<Station | null>(null)
const saving = ref(false)
const formRef = ref<FormInstance>()
const tariffError = ref('')
const defaultPeriods = (): PeriodForm[] => [
  { name: '峰', start: '08:00', end: '22:00', priceYuan: 1.5, serviceYuan: 0.5 },
  { name: '谷', start: '22:00', end: '08:00', priceYuan: 0.8, serviceYuan: 0.5 },
]
const form = reactive({
  tenantId: 0,
  name: '',
  address: '',
  areaCodes: [] as string[],
  defaultStartTime: '22:00',
  settlementTimeoutHours: 24,
  startYuan: 50,
  stopYuan: 20,
  warnYuan: 30,
  preAuthYuan: 0,
  maxOverdraftYuan: 0,
  contactPhone: '',
  businessHours: '',
  lng: 0,
  lat: 0,
  freeMinutes: 0,
  minFeeYuan: 0,
  maxFeeYuan: 0,
  tariffMode: 'flat' as 'flat' | 'tou',
  priceYuan: 1.5,
  serviceYuan: 0,
  lossPercent: 0,
  periods: [] as PeriodForm[],
})

const rules: FormRules = {
  tenantId: [{ validator: (_r, v, cb) => (!auth.isSuper || editing.value || v > 0) ? cb() : cb(new Error('请选择所属租户')), trigger: 'change' }],
  name: [{ required: true, message: '请输入场站名称', trigger: 'blur' }],
  address: [{ required: true, message: '请输入详细地址', trigger: 'blur' }],
  areaCodes: [{ type: 'array', required: true, message: '请选择所在地区（用于生成桩编号）', trigger: 'change' }],
  defaultStartTime: [{ required: true, message: '请输入默认启动时刻', trigger: 'blur' }],
}

function addPeriod() {
  form.periods.push({ name: '平', start: '', end: '', priceYuan: 1, serviceYuan: 0 })
}
function removePeriod(i: number) {
  form.periods.splice(i, 1)
}

// 前端校验分时段必须严格覆盖全天 24 小时、无重叠无空隙。
function validateTariffCoverage(): boolean {
  const hhmm = (s: string): number => {
    const m = /^(\d{1,2}):(\d{2})$/.exec(s.trim())
    if (!m) return -1
    const h = Number(m[1]), min = Number(m[2])
    if (min < 0 || min > 59) return -1
    if (h === 24 && min === 0) return 1440 // 24:00 表示当天结束
    if (h < 0 || h > 23) return -1
    return h * 60 + min
  }
  const covered = new Array<boolean>(1440).fill(false)
  for (const p of form.periods) {
    const start = hhmm(p.start), endRaw = hhmm(p.end)
    if (start < 0 || endRaw < 0) { tariffError.value = `时段 ${p.start || '?'} - ${p.end || '?'} 的时间格式应为 HH:MM（结束可为 24:00）`; return false }
    if (start >= 1440) { tariffError.value = '时段开始时间不能为 24:00'; return false }
    // 结束为 XX:59 时视为覆盖到该分钟结束（+1 分钟），兼容 06:59/07:00 这种相邻写法
    const end = endRaw >= 0 && endRaw % 60 === 59 ? endRaw + 1 : endRaw
    // 半小时对齐：协议 0x0A 只有 48 个半小时段，桩屏按 :00/:30 切换费率。
    // 平台侧同样按半小时槽匹配，边界不对齐会出现「桩屏价 ≠ 扣费价」的争议。
    if (start % 30 !== 0) { tariffError.value = `时段 ${p.start} 的开始时间必须对齐到半小时（:00 或 :30）`; return false }
    if (end % 30 !== 0) { tariffError.value = `时段 ${p.end} 的结束时间必须对齐到半小时（:00 或 :30）`; return false }
    if (p.priceYuan <= 0) { tariffError.value = '每个时段的电价必须大于 0'; return false }
    let e = end
    if (e <= start) e += 1440
    for (let m = start; m < e; m++) {
      const idx = m >= 1440 ? m - 1440 : m
      if (covered[idx]) { tariffError.value = '时段之间存在重叠，请检查'; return false }
      covered[idx] = true
    }
  }
  if (!covered.every(Boolean)) { tariffError.value = '分时段必须覆盖全天 24 小时，存在未覆盖的时间段'; return false }
  tariffError.value = ''
  return true
}

function openCreate() {
  editing.value = null
  tariffError.value = ''
  Object.assign(form, {
    tenantId: tenants.value[0]?.id || 0,
    name: '', address: '', areaCodes: [], defaultStartTime: '22:00',
    settlementTimeoutHours: 24, startYuan: 50, stopYuan: 20, warnYuan: 30,
    preAuthYuan: 0, maxOverdraftYuan: 0,
    contactPhone: '', businessHours: '', lng: 0, lat: 0,
    freeMinutes: 0, minFeeYuan: 0, maxFeeYuan: 0,
    tariffMode: 'flat', priceYuan: 1.5, serviceYuan: 0, lossPercent: 0,
    periods: defaultPeriods(),
  })
  dialogVisible.value = true
}

async function openEdit(row: Station) {
  editing.value = row
  tariffError.value = ''
  Object.assign(form, {
    name: row.name, address: row.address,
    areaCodes: areaCodesFromCode(row.areaCode || ''),
    defaultStartTime: row.defaultStartTime,
    settlementTimeoutHours: row.settlementTimeoutHours,
    startYuan: centsToYuan(row.startThresholdCents),
    stopYuan: centsToYuan(row.stopThresholdCents),
    warnYuan: centsToYuan(row.warnThresholdCents),
    preAuthYuan: centsToYuan(row.preAuthCents ?? 0),
    maxOverdraftYuan: centsToYuan(row.maxOverdraftCents ?? 0),
    contactPhone: row.contactPhone ?? '',
    businessHours: row.businessHours ?? '',
    lng: row.lng ?? 0,
    lat: row.lat ?? 0,
    freeMinutes: row.freeMinutes ?? 0,
    minFeeYuan: centsToYuan(row.minFeeCents ?? 0),
    maxFeeYuan: centsToYuan(row.maxFeeCents ?? 0),
    tariffMode: row.tariffMode === 'tou' ? 'tou' : 'flat',
    priceYuan: centsToYuan(row.priceCentsPerKwh ?? 150),
    serviceYuan: centsToYuan(row.serviceFeeCentsPerKwh ?? 0),
    lossPercent: row.lossPercent ?? 0,
    periods: defaultPeriods(),
  })
  if (form.tariffMode === 'tou') {
    try {
      const cfg = await stationsApi.tariffs(row.id)
      form.priceYuan = centsToYuan(cfg.priceCentsPerKwh)
      form.serviceYuan = centsToYuan(cfg.serviceFeeCentsPerKwh)
      form.lossPercent = cfg.lossPercent ?? 0
      form.periods = cfg.periods.map((p) => ({
        name: p.name, start: p.start, end: p.end,
        priceYuan: centsToYuan(p.priceCentsPerKwh), serviceYuan: centsToYuan(p.serviceCentsPerKwh),
      }))
    } catch (error) {
      ElMessage.error(errorText(error))
    }
  }
  dialogVisible.value = true
}

async function removeStation(row: Station) {
  try {
    await ElMessageBox.confirm(
      `确认删除场站「${row.name}」？场站下仍有充电桩、充电枪或订单时无法删除。`,
      '删除场站',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  try {
    await stationsApi.remove(row.id)
    ElMessage.success('场站已删除')
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

async function save() {
  if (!formRef.value) return
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  if (form.tariffMode === 'tou' && !validateTariffCoverage()) return
  const area = resolveArea(form.areaCodes)
  const periods: TariffPeriodInput[] = form.tariffMode === 'tou'
    ? form.periods.map((p) => ({
        name: p.name, start: p.start, end: p.end,
        priceCentsPerKwh: yuanToCents(p.priceYuan), serviceCentsPerKwh: yuanToCents(p.serviceYuan),
      }))
    : []
  const payload: StationInput = {
    tenantId: form.tenantId,
    name: form.name,
    address: form.address,
    areaCode: area.code,
    areaName: area.name,
    defaultStartTime: form.defaultStartTime,
    settlementTimeoutHours: form.settlementTimeoutHours,
    startThresholdCents: yuanToCents(form.startYuan),
    stopThresholdCents: yuanToCents(form.stopYuan),
    warnThresholdCents: yuanToCents(form.warnYuan),
    preAuthCents: yuanToCents(form.preAuthYuan),
    maxOverdraftCents: yuanToCents(form.maxOverdraftYuan),
    contactPhone: form.contactPhone,
    businessHours: form.businessHours,
    lng: form.lng,
    lat: form.lat,
    freeMinutes: form.freeMinutes,
    minFeeCents: yuanToCents(form.minFeeYuan),
    maxFeeCents: yuanToCents(form.maxFeeYuan),
    priceCentsPerKwh: yuanToCents(form.priceYuan),
    serviceFeeCentsPerKwh: yuanToCents(form.serviceYuan),
    lossPercent: form.lossPercent,
    tariffMode: form.tariffMode,
    periods,
  }
  saving.value = true
  try {
    if (editing.value) {
      await stationsApi.update(editing.value.id, payload)
    } else {
      await stationsApi.create(payload)
    }
    ElMessage.success('保存成功')
    dialogVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.tariff-hint { font-size: 12px; color: #909399; margin: 4px 0 12px; line-height: 1.6; }
.tariff-error { font-size: 12px; color: #f56c6c; margin-top: 8px; }
.form-hint { font-size: 12px; color: #909399; line-height: 1.5; margin-top: 2px; }
</style>
