<template>
  <div class="page">
    <div class="page-header">
      <h2 class="page-title">审计日志</h2>
      <div class="page-actions">
        <el-select v-model="filterAction" clearable placeholder="动作类型" style="width: 180px" @change="load">
          <el-option v-for="(text, key) in ACTION_TEXT" :key="key" :label="text" :value="key" />
        </el-select>
        <el-button @click="load">刷新</el-button>
      </div>
    </div>

    <el-alert
      type="info"
      title="审计日志只增不改"
      description="记录登录、改密、费率调整、充值退款等关键操作，用于事后追溯。日志保留 180 天。"
      show-icon
      :closable="false"
      style="margin-bottom: 16px"
    />

    <div class="table-wrap">
      <el-table :data="list" border v-loading="loading" min-width="1000">
        <el-table-column prop="createdAt" label="时间" width="180">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
        </el-table-column>
        <el-table-column label="操作人" width="160">
          <template #default="{ row }">
            <span>#{{ row.operatorId }}</span>
            <el-tag size="small" style="margin-left: 6px">{{ roleText(row.operatorRole) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="动作" width="130">
          <template #default="{ row }">
            <el-tag size="small" :type="actionTag(row.action)">{{ actionText(row.action) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="target" label="对象" min-width="140">
          <template #default="{ row }">{{ row.target || '—' }}</template>
        </el-table-column>
        <el-table-column prop="detail" label="详情" min-width="280" show-overflow-tooltip />
        <el-table-column prop="ip" label="IP" width="140">
          <template #default="{ row }">{{ row.ip || '—' }}</template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { auditLogsApi, type AuditLog } from '@/api/alerts'
import { formatDate, roleText } from '@/utils/format'
import { errorText } from '@/utils/error'

const list = ref<AuditLog[]>([])
const loading = ref(false)
const filterAction = ref('')

/** 动作类型中文名。后端 auditAction 常量集对应的展示文案。 */
const ACTION_TEXT: Record<string, string> = {
  login: '登录',
  login_failed: '登录失败',
  logout: '登出',
  password_change: '修改密码',
  password_reset: '重置密码',
  tariff_change: '费率调整',
  tenant_change: '租户变更',
  user_change: '用户变更',
  wallet_change: '资金变动',
  order_settle: '订单结算',
  settings_change: '配置变更',
}

function actionText(action: string): string {
  return ACTION_TEXT[action] || action
}

function actionTag(action: string): 'danger' | 'warning' | 'success' | 'info' {
  if (action === 'login_failed' || action === 'password_reset') return 'danger'
  if (action === 'wallet_change' || action === 'order_settle') return 'warning'
  if (action === 'login' || action === 'logout') return 'info'
  return 'success'
}

async function load() {
  loading.value = true
  try {
    list.value = await auditLogsApi.list({ action: filterAction.value || undefined })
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
