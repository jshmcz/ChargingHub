<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">设备指令</h2>
      <div class="page-actions">
        <el-input
          v-model="filterDeviceNo"
          placeholder="按桩编号筛选"
          clearable
          style="width: 200px"
          @change="load"
        />
        <el-button @click="load">刷新</el-button>
      </div>
    </div>

    <el-alert
      type="info"
      title="远程指令说明"
      description="桩离线时指令会先落库，桩恢复联网后自动补发；START 指令 10 分钟、STOP 2 小时、其它 1 小时后过期，不会执行过期指令。"
      show-icon
      :closable="false"
      style="margin-bottom: 16px"
    />

    <div class="table-wrap">
      <el-table :data="list" border v-loading="loading" min-width="1000">
        <el-table-column prop="createdAt" label="下发时间" width="180">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
        </el-table-column>
        <el-table-column prop="deviceNo" label="桩编号" width="160" />
        <el-table-column prop="gunCode" label="枪编号" width="180">
          <template #default="{ row }">{{ row.gunCode || '—' }}</template>
        </el-table-column>
        <el-table-column label="指令" width="100">
          <template #default="{ row }">
            <el-tag size="small">{{ commandText(row.command) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="tradeNo" label="交易流水号" min-width="240">
          <template #default="{ row }">{{ row.tradeNo || '—' }}</template>
        </el-table-column>
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <el-tag :type="statusTag(row.status)">{{ statusText(row.status) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="应答时间" width="180">
          <template #default="{ row }">{{ row.ackedAt ? formatDate(row.ackedAt) : '—' }}</template>
        </el-table-column>
        <el-table-column prop="expiresAt" label="过期时间" width="180">
          <template #default="{ row }">{{ row.expiresAt ? formatDate(row.expiresAt) : '—' }}</template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { deviceCommandsApi, type DeviceCommand } from '@/api/alerts'
import { formatDate } from '@/utils/format'
import { errorText } from '@/utils/error'

const list = ref<DeviceCommand[]>([])
const loading = ref(false)
const filterDeviceNo = ref('')

function commandText(command: string): string {
  const map: Record<string, string> = {
    START: '启机',
    STOP: '停机',
    PARAM: '计费模型',
    REBOOT: '重启',
  }
  return map[command] || command
}

function statusText(status: string): string {
  const map: Record<string, string> = {
    pending: '待下发',
    sent: '已下发',
    acked: '已确认',
    failed: '失败',
    expired: '已过期',
  }
  return map[status] || status
}

function statusTag(status: string): 'info' | 'warning' | 'success' | 'danger' {
  if (status === 'acked') return 'success'
  if (status === 'failed') return 'danger'
  if (status === 'expired') return 'info'
  return 'warning'
}

async function load() {
  loading.value = true
  try {
    list.value = await deviceCommandsApi.list({ deviceNo: filterDeviceNo.value || undefined })
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.page-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
}
.page-title {
  margin: 0;
  font-size: 20px;
}
.page-actions {
  display: flex;
  gap: 8px;
}
</style>
