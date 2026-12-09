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
  type TagType,
} from 'vant'
import { deviceCommandsApi, type DeviceCommand } from '@/api/alerts'
import { formatTime } from '@/utils/format'

const commands = ref<DeviceCommand[]>([])
const loading = ref(true)
const refreshing = ref(false)

const STATUS_TEXT: Record<string, string> = {
  pending: '待下发',
  sent: '已下发',
  acked: '已回执',
  failed: '失败',
  expired: '已过期',
}

const STATUS_TYPE: Record<string, TagType> = {
  pending: 'warning',
  sent: 'primary',
  acked: 'success',
  failed: 'danger',
  expired: 'default',
}

const COMMAND_TEXT: Record<string, string> = {
  REBOOT: '远程重启',
  PARAM: '下发计费模型',
}

async function load(): Promise<void> {
  loading.value = true
  try {
    commands.value = await deviceCommandsApi.list()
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
    <NavBar title="设备指令" />
    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading"><Loading type="spinner" /></div>
      <Empty v-else-if="commands.length === 0" image="search" description="暂无指令记录" />
      <CellGroup v-else inset>
        <Cell
          v-for="item in commands"
          :key="item.id"
          :title="`${item.deviceNo} · ${COMMAND_TEXT[item.command] || item.command}`"
          :label="`${formatTime(item.createdAt)}${item.tradeNo ? ' · 流水 ' + item.tradeNo : ''}`"
        >
          <template #value>
            <Tag size="medium" :type="STATUS_TYPE[item.status] || 'default'">
              {{ STATUS_TEXT[item.status] || item.status }}
            </Tag>
          </template>
        </Cell>
      </CellGroup>
    </PullRefresh>
  </div>
</template>
