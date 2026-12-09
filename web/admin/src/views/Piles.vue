<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">桩与枪管理</h2>
      <div class="header-actions">
        <el-button @click="openImport">批量导入</el-button>
        <el-button type="primary" @click="openCreate">新建桩</el-button>
      </div>
    </div>

    <div class="table-toolbar">
      <span class="text-muted">按桩筛选</span>
      <el-input
        v-model="keywordFilter"
        placeholder="输入桩编号 / 场站名 / 租户模糊查询"
        clearable
        style="width: 300px"
        @keyup.enter="load"
        @clear="load"
      />
      <span class="text-muted">按场站筛选</span>
      <el-select v-model="filterStationId" style="width: 200px">
        <el-option label="全部场站" :value="0" />
        <el-option v-for="station in stations" :key="station.id" :label="station.name" :value="station.id" />
      </el-select>
      <el-button @click="load">查询</el-button>
      <el-button @click="keywordFilter = ''; filterStationId = 0; load()">全部</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="1000">
        <el-table-column prop="deviceNo" label="桩编号" min-width="160" />
        <el-table-column label="所属场站" min-width="140">
          <template #default="{ row }">{{ stationName(row.stationId) }}</template>
        </el-table-column>
        <el-table-column v-if="auth.isSuper" prop="tenantName" label="所属租户" min-width="140" />
        <el-table-column label="枪数" width="90">
          <!--
            用后端返回的 gunCount 字段，不要用 row.guns?.length：
            列表接口从不返回 guns 数组（那是一次性全量数据），
            所以 guns?.length 恒为 undefined，这一列永远显示 '-'。
          -->
          <template #default="{ row }">{{ row.gunCount ?? '-' }}</template>
        </el-table-column>
        <el-table-column label="固件版本" width="120">
          <template #default="{ row }">{{ row.firmwareVersion || '-' }}</template>
        </el-table-column>
        <el-table-column label="额定功率" width="110">
          <template #default="{ row }">
            {{ row.ratedPowerKw ? `${row.ratedPowerKw} kW` : '-' }}
          </template>
        </el-table-column>
        <el-table-column label="运维状态" width="120">
          <template #default="{ row }">
            <el-tag :type="maintenanceTagType(row.maintenanceStatus)">
              {{ maintenanceText(row.maintenanceStatus) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="健康度" width="100">
          <template #default="{ row }">
            <el-progress
              v-if="row.health !== undefined && row.health !== null"
              :percentage="row.health"
              :stroke-width="12"
              :color="healthColor(row.health)"
              :format="() => `${row.health}`"
            />
            <span v-else>-</span>
          </template>
        </el-table-column>
        <el-table-column label="接入协议" width="150">
          <template #default>
            <el-tag type="success" size="small">云快充 V1.6</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="设备状态" width="110">
          <template #default="{ row }">
            <el-tag :type="deviceStatusTagType(row.status)">
              {{ deviceStatusText(row.status) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="启用" width="100">
          <template #default="{ row }">
            <el-switch
              :model-value="row.enabled !== false"
              active-text="开"
              inactive-text="关"
              @change="(val: boolean) => toggleEnabled(row, val)"
            />
          </template>
        </el-table-column>
        <el-table-column label="邮件通知" width="110">
          <template #default="{ row }">
            <el-switch
              :model-value="row.notifyEnabled !== false"
              active-text="开"
              inactive-text="关"
              @change="(val: boolean) => toggleNotify(row, val)"
            />
          </template>
        </el-table-column>
        <el-table-column label="操作" width="380" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openGuns(row)">查看枪</el-button>
            <el-button link type="warning" @click="openEdit(row)">编辑</el-button>
            <el-button link type="warning" @click="openCommand(row)">远程指令</el-button>
            <el-button link type="danger" @click="removePile(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <div class="pagination-wrapper">
      <el-pagination
        background
        layout="total, prev, pager, next"
        :total="filteredList.length"
        v-model:current-page="page"
        :page-size="pageSize"
      />
    </div>

    <el-dialog v-model="createVisible" title="新建桩" width="460px">
      <el-form ref="formRef" :model="form" :rules="rules" label-width="100px">
        <el-form-item label="所属场站" prop="stationId">
          <el-select v-model="form.stationId" style="width: 100%">
            <el-option v-for="station in stations" :key="station.id" :label="station.name" :value="station.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="枪数量" prop="gunCount">
          <el-input-number v-model="form.gunCount" :min="1" :max="32" />
          <div class="text-muted" style="margin-top: 4px; font-size: 12px">
            桩编号按云快充标准自动生成 14 位（6 位区划码 + 8 位流水），每把枪自动分配 16 位编号和二维码；设备按桩编号接入，无需密钥
          </div>
        </el-form-item>
        <el-form-item label="邮件通知">
          <el-switch v-model="form.notifyEnabled" active-text="开启" inactive-text="关闭" />
          <div class="text-muted" style="font-size: 12px">
            关闭后本桩所有充电事件的邮件通知将不再发送（站点级 SMTP 需先启用）
          </div>
        </el-form-item>
        <el-form-item label="额定功率">
          <el-input-number v-model="form.ratedPowerKw" :min="0" :max="1000" :step="7" />
          <span style="margin-left: 8px">kW</span>
          <div class="text-muted" style="font-size: 12px">
            用于展示与充电时长预估；0 表示未登记，不参与任何计费计算
          </div>
        </el-form-item>
        <el-form-item label="运维状态">
          <el-select v-model="form.maintenanceStatus" style="width: 100%">
            <el-option label="正常" value="normal" />
            <el-option label="故障" value="fault" />
            <el-option label="检修中" value="maintenance" />
          </el-select>
          <div class="text-muted" style="font-size: 12px">
            标记为故障或检修中的桩会拒绝新的充电启动与新预约（不影响正在充电的订单）
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="createVisible = false">取消</el-button>
          <el-button type="primary" :loading="saving" @click="create">确定</el-button>
        </div>
      </template>
    </el-dialog>

    <el-dialog v-model="gunVisible" title="设备枪列表" width="640px">
      <div class="text-muted" style="margin-bottom: 12px">
        场站：{{ gunStationName }} · 设备：{{ gunDeviceNo }}
      </div>
      <div class="table-wrap">
        <el-table :data="guns" border size="small" min-width="620">
          <el-table-column prop="gunCode" label="枪编号(18位)" min-width="200">
            <template #default="{ row }">
              <span class="gun-code">{{ row.gunCode || '-' }}</span>
            </template>
          </el-table-column>
          <el-table-column label="序号" width="80">
            <template #default="{ row }">{{ row.gunNo }}</template>
          </el-table-column>
          <el-table-column label="状态" width="110">
            <template #default="{ row }">
              <el-tag>{{ gunStatusText(row.status) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="二维码" width="120" fixed="right">
            <template #default="{ row }">
              <el-button link type="primary" size="small" @click="downloadQr(row)">下载</el-button>
            </template>
          </el-table-column>
        </el-table>
      </div>
    </el-dialog>

    <el-dialog v-model="importVisible" title="批量导入充电桩" width="560px">
      <el-form :model="importForm" label-width="100px">
        <el-form-item label="默认场站">
          <el-select v-model="importForm.stationId" style="width: 100%" placeholder="请选择场站">
            <el-option v-for="station in stations" :key="station.id" :label="station.name" :value="station.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="桩清单">
          <el-input
            v-model="importForm.text"
            type="textarea"
            :rows="10"
            placeholder="每行一根桩，格式：桩编号,枪数量&#10;例如：&#10;32068400000001,2&#10;32068400000002,1&#10;桩编号可留空（只填枪数量），由平台自动生成"
          />
          <div class="text-muted" style="margin-top: 4px; font-size: 12px">
            单次最多 200 根。桩编号留空时按场站区划码自动生成 14 位编号。
          </div>
        </el-form-item>
      </el-form>
      <el-alert
        v-if="importResult"
        :type="importResult.failed.length > 0 ? 'warning' : 'success'"
        :title="`成功 ${importResult.created.length} 根，失败 ${importResult.failed.length} 根`"
        :closable="false"
        show-icon
        style="margin-top: 8px"
      />
      <el-table v-if="importResult && importResult.failed.length > 0" :data="importResult.failed" size="small" border style="margin-top: 8px">
        <el-table-column prop="index" label="行号" width="70" />
        <el-table-column prop="reason" label="失败原因" min-width="220" />
      </el-table>
      <template #footer>
        <el-button @click="importVisible = false">关闭</el-button>
        <el-button type="primary" :loading="importSaving" @click="submitImport">开始导入</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="editVisible" title="编辑充电桩" width="460px">
      <el-form :model="editForm" label-width="100px">
        <el-form-item label="桩编号">
          <span>{{ editPile?.deviceNo || '—' }}</span>
        </el-form-item>
        <el-form-item label="额定功率">
          <el-input-number v-model="editForm.ratedPowerKw" :min="0" :max="1000" :step="7" />
          <span style="margin-left: 8px">kW</span>
        </el-form-item>
        <el-form-item label="运维状态">
          <el-select v-model="editForm.maintenanceStatus" style="width: 100%">
            <el-option label="正常" value="normal" />
            <el-option label="故障" value="fault" />
            <el-option label="检修中" value="maintenance" />
          </el-select>
        </el-form-item>
      </el-form>
      <div class="text-muted" style="font-size: 12px">
        运维状态是人工标记，与「设备状态」（心跳维护）互不影响。
        标记为故障/检修后，该桩将拒绝新的充电启动与新预约。
      </div>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="editVisible = false">取消</el-button>
          <el-button type="primary" :loading="editSaving" @click="submitEdit">保存</el-button>
        </div>
      </template>
    </el-dialog>

    <el-dialog v-model="commandVisible" title="远程指令" width="420px">
      <el-form :model="commandForm" label-width="100px">
        <el-form-item label="目标桩">
          <span>{{ commandPile?.deviceNo || '—' }}</span>
        </el-form-item>
        <el-form-item label="指令">
          <el-radio-group v-model="commandForm.command">
            <el-radio value="REBOOT">远程重启</el-radio>
            <el-radio value="PARAM">下发计费模型</el-radio>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <div class="text-muted" style="font-size: 12px">
        桩离线时指令会先落库，恢复联网后自动补发；1 小时未送达即过期。
      </div>
      <template #footer>
        <el-button @click="commandVisible = false">取消</el-button>
        <el-button type="primary" :loading="commandSending" @click="submitCommand">下发</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { gunsApi, pilesApi } from '@/api/piles'
import type { PileImportResult, PileInput } from '@/api/piles'
import { deviceCommandsApi } from '@/api/alerts'
import type { Gun, Pile, PileMaintenanceStatus, Station } from '@/api/types'
import { stationsApi } from '@/api/stations'
import { useAuthStore } from '@/stores/auth'
import { errorText } from '@/utils/error'

const auth = useAuthStore()

// 批量导入
const importVisible = ref(false)
const importSaving = ref(false)
const importResult = ref<PileImportResult | null>(null)
const importForm = reactive({ stationId: 0, text: '' })

// 远程指令
const commandVisible = ref(false)
const commandSending = ref(false)
const commandPile = ref<Pile | null>(null)
const commandForm = reactive<{ command: 'REBOOT' | 'PARAM' }>({ command: 'REBOOT' })

function openImport() {
  importResult.value = null
  importForm.stationId = filterStationId.value || stations.value[0]?.id || 0
  importForm.text = ''
  importVisible.value = true
}

/**
 * 解析批量导入文本。
 * 每行格式：桩编号,枪数量,额定功率。桩编号可留空。
 *
 * 数字按出现顺序解释为「枪数、额定功率」，非数字字段视为桩编号。
 */
function parseImportText(text: string): { deviceNo?: string; gunCount: number; ratedPowerKw?: number }[] {
  const items: { deviceNo?: string; gunCount: number; ratedPowerKw?: number }[] = []
  // 桩编号是 14 位 BCD，纯数字；必须与「枪数」区分开，
  // 否则 "32068400000001,2" 会被解析成枪数 32068400000001。
  const isDeviceNo = (p: string) => /^\d{10,}$/.test(p)
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const parts = line.split(/[,，\s]+/).filter(Boolean)
    const deviceNo = parts.find(isDeviceNo)
    const numbers = parts
      .filter((p) => !isDeviceNo(p) && /^\d+(\.\d+)?$/.test(p))
      .map((p) => Number(p))
    const gunCount = numbers[0] ?? 1
    const rated = numbers[1]
    items.push({
      deviceNo,
      gunCount: Number.isFinite(gunCount) && gunCount > 0 ? Math.min(32, Math.floor(gunCount)) : 1,
      ratedPowerKw: Number.isFinite(rated) && rated > 0 ? Math.min(1000, rated) : undefined,
    })
  }
  return items
}

async function submitImport() {
  const items = parseImportText(importForm.text)
  if (items.length === 0) {
    ElMessage.warning('请填写至少一行桩清单')
    return
  }
  if (items.length > 200) {
    ElMessage.warning('单次最多导入 200 根桩')
    return
  }
  importSaving.value = true
  try {
    const res = await pilesApi.import({ stationId: importForm.stationId, items })
    importResult.value = res
    if (res.failed.length === 0) {
      ElMessage.success(`导入成功，共 ${res.created.length} 根`)
      importVisible.value = false
      await load()
    } else {
      ElMessage.warning(`部分失败：成功 ${res.created.length} 根，失败 ${res.failed.length} 根`)
      await load()
    }
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    importSaving.value = false
  }
}

function openCommand(pile: Pile) {
  commandPile.value = pile
  commandForm.command = 'REBOOT'
  commandVisible.value = true
}

async function submitCommand() {
  if (!commandPile.value) return
  commandSending.value = true
  try {
    await deviceCommandsApi.send(commandPile.value.id, commandForm.command)
    ElMessage.success('指令已下发')
    commandVisible.value = false
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    commandSending.value = false
  }
}

/**
 * 删除充电桩。
 * 桩下还有枪、枪上有订单或预约时服务端会拒绝 —— 这是有意的：
 * 删桩会让历史订单失去关联，运营要先处理完在充订单。
 */
async function removePile(pile: Pile) {
  try {
    await ElMessageBox.confirm(
      `确认删除充电桩 ${pile.deviceNo}？该操作不可撤销。`,
      '删除充电桩',
      { type: 'warning', confirmButtonText: '确认删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  try {
    await pilesApi.remove(pile.id)
    ElMessage.success('充电桩已删除')
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}
const loading = ref(false)
const stations = ref<Station[]>([])
const piles = ref<Pile[]>([])
const keywordFilter = ref('')
const filterStationId = ref(0)
const page = ref(1)
const pageSize = 10


async function load() {
  loading.value = true
  try {
    const [stationList, pileList] = await Promise.all([
      stationsApi.list(),
      pilesApi.list(keywordFilter.value || undefined),
    ])
    stations.value = stationList
    piles.value = pileList
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(load)

const filteredList = computed(() =>
  filterStationId.value
    ? piles.value.filter((pile) => pile.stationId === filterStationId.value)
    : piles.value,
)
const pagedList = computed(() =>
  filteredList.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)

function stationName(stationId: number): string {
  return stations.value.find((item) => item.id === stationId)?.name ?? String(stationId)
}

/** 设备连通状态：由设备心跳自动维护，运营侧只读 */
function deviceStatusText(status: string): string {
  if (status === 'online') return '在线'
  if (status === 'offline') return '离线'
  if (status === 'pending') return '未接入'
  return status || '未知'
}

function deviceStatusTagType(status: string): 'success' | 'info' | 'warning' {
  if (status === 'online') return 'success'
  if (status === 'pending') return 'warning'
  return 'info'
}

/**
 * 枪业务状态文案。
 *
 * 取值必须与后端 guns.status 严格一致：idle / charging / fault。
 * 早期这里还列了 reserved / offline —— 后端从不写这两个值，
 * 是凭想象加的；真正需要的 fault（桩端上报硬件故障）反而漏了。
 */
function gunStatusText(status: string): string {
  const map: Record<string, string> = {
    idle: '空闲',
    charging: '充电中',
    fault: '故障',
  }
  return map[status] || status
}

/** 健康度配色：>=80 绿、>=50 黄、否则红 */
function healthColor(health: number): string {
  if (health >= 80) return '#67c23a'
  if (health >= 50) return '#e6a23c'
  return '#f56c6c'
}

/** 运维状态（人工标记）文案。取值必须与后端 piles.maintenance_status 一致。 */
function maintenanceText(status?: string): string {
  if (status === 'fault') return '故障'
  if (status === 'maintenance') return '检修中'
  if (status === 'normal' || !status) return '正常'
  return status
}

function maintenanceTagType(status?: string): 'success' | 'danger' | 'warning' {
  if (status === 'fault') return 'danger'
  if (status === 'maintenance') return 'warning'
  return 'success'
}

/** 启用/停用：仅影响是否接受新的充电启动，与设备在线状态无关 */
async function toggleEnabled(row: Pile, enabled: boolean) {
  try {
    await pilesApi.updateEnabled(row.id, enabled)
    row.enabled = enabled
    ElMessage.success(enabled ? '已启用该充电桩' : '已停用该充电桩')
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

async function toggleNotify(row: Pile, enabled: boolean) {
  try {
    await pilesApi.updateNotify(row.id, enabled)
    row.notifyEnabled = enabled
    ElMessage.success(enabled ? '已开启邮件通知' : '已关闭邮件通知')
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

const gunVisible = ref(false)
const guns = ref<Gun[]>([])
const gunStationName = ref('')
const gunDeviceNo = ref('')

async function openGuns(pile: Pile) {
  try {
    const all = await gunsApi.list(pile.stationId)
    const matched = all.filter((gun) => gun.pileId === pile.id)
    guns.value = matched.length > 0 ? matched : all
    gunStationName.value = stationName(pile.stationId)
    gunDeviceNo.value = pile.deviceNo
    gunVisible.value = true
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

async function downloadQr(gun: Gun) {
  try {
    await pilesApi.downloadQrcode(gun.id, `枪-${gun.gunCode || gun.id}.png`)
    ElMessage.success('二维码已下载')
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

const createVisible = ref(false)
const saving = ref(false)
const formRef = ref<FormInstance>()
const form = reactive({
  stationId: 0,
  gunCount: 1,
  notifyEnabled: true,
  ratedPowerKw: 0,
  maintenanceStatus: 'normal' as PileMaintenanceStatus,
})

const rules: FormRules = {
  stationId: [{ required: true, message: '请选择场站', trigger: 'change' }],
}

function openCreate() {
  Object.assign(form, {
    stationId: filterStationId.value || 0,
    gunCount: 1,
    notifyEnabled: true,
    ratedPowerKw: 0,
    maintenanceStatus: 'normal',
  })
  createVisible.value = true
}

async function create() {
  if (!formRef.value) return
  try {
    await formRef.value.validate()
  } catch {
    return
  }
  const payload: PileInput = {
    stationId: form.stationId,
    gunCount: form.gunCount,
    notifyEnabled: form.notifyEnabled,
    ratedPowerKw: form.ratedPowerKw,
    maintenanceStatus: form.maintenanceStatus,
  }
  saving.value = true
  try {
    await pilesApi.create(payload)
    ElMessage.success('新建成功，枪已自动生成')
    createVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    saving.value = false
  }
}

// 编辑充电桩（额定功率 + 运维状态）
const editVisible = ref(false)
const editSaving = ref(false)
const editPile = ref<Pile | null>(null)
const editForm = reactive({
  ratedPowerKw: 0,
  maintenanceStatus: 'normal' as PileMaintenanceStatus,
})

function openEdit(pile: Pile) {
  editPile.value = pile
  editForm.ratedPowerKw = pile.ratedPowerKw ?? 0
  editForm.maintenanceStatus = (pile.maintenanceStatus || 'normal') as PileMaintenanceStatus
  editVisible.value = true
}

async function submitEdit() {
  if (!editPile.value) return
  editSaving.value = true
  try {
    await pilesApi.updateRatedPower(editPile.value.id, editForm.ratedPowerKw)
    await pilesApi.updateMaintenance(editPile.value.id, editForm.maintenanceStatus)
    ElMessage.success('已保存')
    editVisible.value = false
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    editSaving.value = false
  }
}
</script>
