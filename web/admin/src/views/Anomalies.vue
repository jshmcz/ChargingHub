<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">账实差异</h2>
      <div class="page-actions">
        <el-input
          v-model="filterOrderId"
          placeholder="订单 ID"
          clearable
          style="width: 150px"
          @keyup.enter="load"
          @clear="load"
        />
        <el-input
          v-model="filterDeviceNo"
          placeholder="桩编号"
          clearable
          style="width: 190px"
          @keyup.enter="load"
          @clear="load"
        />
        <el-button @click="load">刷新</el-button>
      </div>
    </div>

    <el-alert
      type="info"
      title="这里记录桩屏与平台账单不一致的订单"
      description="已结算订单的补送电量若低于平台账面，平台不会改账，仅记录差异：桩端会收到成功回执并清除本地账单。差异过大时请核对表计与结算电量。"
      show-icon
      :closable="false"
      style="margin-bottom: 12px"
    />

    <el-alert
      v-if="!loading && list.length === 0"
      type="success"
      title="暂无账实差异记录"
      :closable="false"
    />

    <div class="table-wrap">
      <el-table :data="list" border v-loading="loading" min-width="900">
        <el-table-column prop="createdAt" label="发现时间" width="180">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
        </el-table-column>
        <el-table-column prop="orderId" label="订单 ID" width="110" />
        <el-table-column prop="deviceNo" label="桩编号" width="170">
          <template #default="{ row }">{{ row.deviceNo || '—' }}</template>
        </el-table-column>
        <el-table-column label="原因" width="200">
          <template #default="{ row }">{{ reasonText(row.reason) }}</template>
        </el-table-column>
        <el-table-column label="桩端电量" width="130">
          <template #default="{ row }">{{ (row.reportedWh / 1000).toFixed(2) }} 度</template>
        </el-table-column>
        <el-table-column label="平台账面" width="130">
          <template #default="{ row }">{{ (row.bookedWh / 1000).toFixed(2) }} 度</template>
        </el-table-column>
        <el-table-column label="差额" min-width="130">
          <template #default="{ row }">
            <span :class="row.bookedWh - row.reportedWh > 0 ? 'text-warn' : ''">
              {{ ((row.bookedWh - row.reportedWh) / 1000).toFixed(2) }} 度
            </span>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { anomaliesApi, type OrderAnomaly } from '@/api/anomalies'
import { formatDate } from '@/utils/format'
import { errorText } from '@/utils/error'

const list = ref<OrderAnomaly[]>([])
const loading = ref(false)
const filterOrderId = ref('')
const filterDeviceNo = ref('')

async function load(): Promise<void> {
  loading.value = true
  try {
    list.value = await anomaliesApi.list({
      orderId: filterOrderId.value ? Number(filterOrderId.value) : undefined,
      deviceNo: filterDeviceNo.value || undefined,
    })
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

function reasonText(reason: string): string {
  if (reason === 'settled_order_energy_mismatch') return '已结算订单电量不一致'
  return reason || '未知原因'
}

onMounted(load)
</script>

<style scoped>
.text-warn {
  color: #d97706;
  font-weight: 600;
}
</style>
