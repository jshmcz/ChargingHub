<script setup lang="ts">
import { onMounted, ref } from 'vue'
import {
  Cell,
  CellGroup,
  Empty,
  Loading,
  NavBar,
  PullRefresh,
  Tag,
} from 'vant'
import { auditLogsApi, type AuditLog } from '@/api/alerts'
import { formatTime } from '@/utils/format'

const logs = ref<AuditLog[]>([])
const loading = ref(true)
const refreshing = ref(false)

async function load(): Promise<void> {
  loading.value = true
  try {
    logs.value = await auditLogsApi.list()
  } finally {
    loading.value = false
  }
}

async function onRefresh(): Promise<void> {
  await load()
  refreshing.value = false
}

onMounted(load)
</script>

<template>
  <div class="page--plain">
    <NavBar title="审计日志" />
    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading"><Loading type="spinner" /></div>
      <Empty v-else-if="logs.length === 0" image="search" description="暂无审计记录" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in logs"
          :key="item.id"
          :title="item.action"
          :label="`${item.target || ''}${item.detail ? ' · ' + item.detail : ''}`"
        >
          <template #value>
            <div class="log-value">
              <Tag size="medium" type="primary">{{ item.operatorRole || '-' }}</Tag>
              <span class="muted text-small">{{ item.ip || '-' }}</span>
              <span class="muted text-small">{{ formatTime(item.createdAt) }}</span>
            </div>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>
  </div>
</template>

<style scoped>
.log-value {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}
</style>
