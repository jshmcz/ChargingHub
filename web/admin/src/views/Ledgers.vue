<template>
  <div class="page-container">
    <div class="page-header">
      <h2 class="page-title">{{ auth.isEndUser ? '我的流水' : '资金流水' }}</h2>
    </div>

    <div v-if="!auth.isEndUser" class="table-toolbar">
      <span class="text-muted">按用户筛选</span>
      <el-input
        v-model="keywordFilter"
        placeholder="输入用户姓名或手机号模糊查询"
        clearable
        style="width: 260px"
        @keyup.enter="load"
        @clear="load"
      />
      <el-button @click="load">查询</el-button>
      <el-button @click="keywordFilter = ''; load()">全部</el-button>
      <el-button type="success" plain :loading="exporting" @click="doExport">导出 CSV</el-button>
    </div>

    <div class="table-wrap">
      <el-table :data="pagedList" border v-loading="loading" min-width="980">
        <el-table-column prop="bizNo" label="流水号" min-width="160" />
        <el-table-column prop="name" label="用户姓名" min-width="120" />
        <el-table-column prop="phone" label="手机号" min-width="140" />
        <el-table-column label="类型" width="110">
          <template #default="{ row }">
            <el-tag :type="row.type === 'refund' ? 'danger' : 'success'">
              {{ ledgerKindText(row.type) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="金额" min-width="130">
          <template #default="{ row }">{{ formatCents(row.amountCents) }}</template>
        </el-table-column>
        <el-table-column label="方式" width="110">
          <template #default="{ row }">{{ methodText(row.method) }}</template>
        </el-table-column>
        <el-table-column label="经办人" min-width="160">
          <template #default="{ row }">
            <template v-if="row.operatorName">{{ row.operatorName }}（{{ row.operatorPhone || '—' }}）</template>
            <span v-else class="text-muted">系统</span>
          </template>
        </el-table-column>
        <el-table-column prop="voucherNo" label="凭证号" min-width="140" />
        <el-table-column prop="remark" label="备注" min-width="160" />
        <el-table-column label="时间" min-width="170">
          <template #default="{ row }">{{ formatDate(row.createdAt) }}</template>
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
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { ledgersApi } from '@/api/wallets'
import { reportsApi } from '@/api/reports'
import type { Ledger } from '@/api/types'
import { formatCents, formatDate, ledgerKindText } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const loading = ref(false)
const exporting = ref(false)
const list = ref<Ledger[]>([])
const keywordFilter = ref('')
const page = ref(1)
const pageSize = 10
const pagedList = computed(() =>
  list.value.slice((page.value - 1) * pageSize, page.value * pageSize),
)

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '加载失败'
}

async function load() {
  loading.value = true
  try {
    list.value = auth.isEndUser
      ? await ledgersApi.my()
      : await ledgersApi.list(keywordFilter.value || undefined)
    page.value = 1
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    loading.value = false
  }
}

async function doExport() {
  exporting.value = true
  try {
    await reportsApi.exportLedgers()
    ElMessage.success('导出已开始，请查看浏览器下载')
  } catch (error) {
    ElMessage.error(errorText(error))
  } finally {
    exporting.value = false
  }
}

onMounted(load)

function methodText(method: string): string {
  const map: Record<string, string> = {
    cash: '现金',
    bank: '银行转账',
    wechat: '微信',
    alipay: '支付宝',
    other: '其他',
  }
  return map[method] || method
}
</script>
