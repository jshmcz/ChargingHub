<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">告警中心</h2>
      <div class="page-actions">
        <el-select v-model="filterStatus" clearable placeholder="状态" style="width: 130px" @change="load">
          <el-option label="未处理" value="open" />
          <el-option label="已处理" value="acked" />
        </el-select>
        <el-select v-model="filterLevel" clearable placeholder="级别" style="width: 130px" @change="load">
          <el-option label="严重" value="critical" />
          <el-option label="警告" value="warning" />
          <el-option label="提示" value="info" />
        </el-select>
        <el-button @click="load">刷新</el-button>
      </div>
    </div>

    <el-alert
      v-if="!loading && list.length === 0"
      type="info"
      title="暂无告警"
      description="充电桩离线、结算失败、枪故障等情况会自动出现在这里。"
      show-icon
      :closable="false"
    />

    <div class="table-wrap">
      <el-table :data="list" border v-loading="loading" min-width="900">
        <el-table-column prop="createdAt" label="时间" width="180">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
        </el-table-column>
        <el-table-column label="级别" width="90">
          <template #default="{ row }">
            <el-tag :type="levelTag(row.level)">{{ levelText(row.level) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="category" label="类别" width="130">
          <template #default="{ row }">{{ categoryText(row.category) }}</template>
        </el-table-column>
        <el-table-column prop="title" label="标题" min-width="200" />
        <el-table-column prop="detail" label="详情" min-width="260" show-overflow-tooltip />
        <el-table-column prop="deviceNo" label="桩编号" width="160">
          <template #default="{ row }">{{ row.deviceNo || '—' }}</template>
        </el-table-column>
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag :type="row.status === 'acked' ? 'info' : 'danger'">
              {{ row.status === 'acked' ? '已处理' : '未处理' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="100" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="row.status !== 'acked'"
              link
              type="primary"
              @click="ack(row)"
            >
              标记已处理
            </el-button>
            <span v-else class="text-muted">—</span>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { alertsApi, type Alert } from '@/api/alerts'
import { formatDate } from '@/utils/format'
import { errorText } from '@/utils/error'

const list = ref<Alert[]>([])
const loading = ref(false)
const filterStatus = ref('')
const filterLevel = ref('')

async function load() {
  loading.value = true
  try {
    list.value = await alertsApi.list({
      status: filterStatus.value || undefined,
      level: filterLevel.value || undefined,
    })
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

async function ack(row: Alert) {
  try {
    await alertsApi.ack(row.id)
    ElMessage.success('已标记为已处理')
    await load()
  } catch (error) {
    ElMessage.error(errorText(error))
  }
}

function levelText(level: string): string {
  if (level === 'critical') return '严重'
  if (level === 'warning') return '警告'
  return '提示'
}

function levelTag(level: string): 'danger' | 'warning' | 'info' {
  if (level === 'critical') return 'danger'
  if (level === 'warning') return 'warning'
  return 'info'
}

function categoryText(category: string): string {
  const map: Record<string, string> = {
    pile_offline: '充电桩离线',
    settle_failed: '结算失败',
    gun_fault: '枪故障',
    command_failed: '指令失败',
    pile_fault: '桩故障',
  }
  return map[category] || category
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
