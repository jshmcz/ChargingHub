<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Button, Cell, CellGroup, Empty, Icon, Loading, NavBar, PullRefresh, Tag, showToast } from 'vant'
import { stationApi } from '@/api/stations'
import type { Gun, Station } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { formatCents } from '@/utils/format'
import { formatDistance, haversineMeters } from '@/utils/distance'

const router = useRouter()
const auth = useAuthStore()

const stations = ref<Station[]>([])
const loading = ref(true)
const refreshing = ref(false)

// 定位状态：null = 未定位；定位失败时不排序，保持后端默认顺序。
const locating = ref(false)
const myPosition = ref<{ lat: number; lng: number } | null>(null)
// 每个场站到当前位置的距离（米）。没有坐标的场站不在表里。
const distances = ref<Record<number, number>>({})

/** 按距离排序后的场站列表；未定位时返回原顺序。 */
const sortedStations = computed(() => {
  const pos = myPosition.value
  if (!pos) return stations.value
  return [...stations.value].sort((a, b) => {
    const da = distances.value[a.id] ?? Number.POSITIVE_INFINITY
    const db = distances.value[b.id] ?? Number.POSITIVE_INFINITY
    return da - db
  })
})

function stationGuns(station: Station): Gun[] {
  return station.guns || station.piles?.flatMap((pile) => pile.guns || []) || []
}

function availableCount(station: Station): number {
  if (typeof station.availableGuns === 'number') return station.availableGuns
  return stationGuns(station).filter((gun) =>
    ['available', 'idle', 'free'].includes(gun.status),
  ).length
}

function totalCount(station: Station): number {
  if (typeof station.totalGuns === 'number') return station.totalGuns
  return stationGuns(station).length
}

/**
 * 获取浏览器定位并计算各场站距离。
 *
 * 定位失败（用户拒绝授权 / 设备不支持 / 超时）不是错误 ——
 * 只是退回到「不按距离排序」，不能因此弹错误提示打扰用户。
 */
async function locate(): Promise<void> {
  if (locating.value) return
  if (!navigator.geolocation) {
    showToast('当前设备不支持定位')
    return
  }
  locating.value = true
  navigator.geolocation.getCurrentPosition(
    (pos) => {
      locating.value = false
      const { latitude, longitude } = pos.coords
      myPosition.value = { lat: latitude, lng: longitude }
      const map: Record<number, number> = {}
      for (const s of stations.value) {
        if (!s.lng || !s.lat) continue
        map[s.id] = haversineMeters(latitude, longitude, s.lat, s.lng)
      }
      distances.value = map
    },
    () => {
      locating.value = false
      showToast('未获取到位置，按默认顺序展示')
    },
    { timeout: 8000, maximumAge: 60000 },
  )
}

async function load(): Promise<void> {
  loading.value = true
  try {
    stations.value = await stationApi.list()
    // 已定位时重新计算距离（场站数据可能有更新）。
    if (myPosition.value) {
      const pos = myPosition.value
      const map: Record<number, number> = {}
      for (const s of stations.value) {
        if (!s.lng || !s.lat) continue
        map[s.id] = haversineMeters(pos.lat, pos.lng, s.lat, s.lng)
      }
      distances.value = map
    }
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
  <div class="page">
    <NavBar :title="`你好，${auth.user?.name || '用户'}`">
      <template #right>
        <Icon name="bell" size="20" @click="router.push('/notifications')" />
      </template>
    </NavBar>

    <CellGroup inset class="quick-group">
      <Cell title="立即充电" label="选择空闲枪启动" is-link to="/charge" />
      <Cell title="我的预约" label="查看预约与启动时间" is-link to="/reservations" />
      <Cell title="通知记录" label="查看发送记录" is-link to="/notifications" />
    </CellGroup>

    <div class="section-title">附近场站</div>

    <div class="locate-bar">
      <span class="muted">
        {{ myPosition ? '已按距离排序' : '可按距离排序' }}
      </span>
      <Button size="mini" plain type="primary" :loading="locating" @click="locate">
        {{ myPosition ? '重新定位' : '定位并排序' }}
      </Button>
    </div>

    <PullRefresh v-model="refreshing" @refresh="onRefresh">
      <div v-if="loading" class="page-loading">
        <Loading type="spinner" />
      </div>
      <Empty v-else-if="stations.length === 0" image="search" description="暂无可用场站" />
      <CellGroup v-else inset>
        <Cell
          v-for="station in sortedStations"
          :key="station.id"
          :title="station.name"
          :label="station.address || '暂无地址信息'"
          is-link
          @click="router.push(`/station/${station.id}`)"
        >
          <template #value>
            <div class="station-meta">
              <Tag :type="availableCount(station) > 0 ? 'success' : 'danger'" size="medium">
                空闲 {{ availableCount(station) }}/{{ totalCount(station) }}
              </Tag>
              <span v-if="distances[station.id] !== undefined" class="muted">
                {{ formatDistance(distances[station.id]) }}
              </span>
              <span class="muted">启动门槛 ¥{{ formatCents(station.startThresholdCents) }}</span>
            </div>
          </template>
        </Cell>
      </CellGroup>
      <div v-if="!loading && stations.length > 0" class="muted list-foot">
        共 {{ stations.length }} 个场站 · 下拉可刷新枪状态
      </div>
    </PullRefresh>
  </div>
</template>

<style scoped>
.quick-group {
  margin-top: 12px;
}

.locate-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 16px 4px;
  font-size: 13px;
}

.station-meta {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
}

.list-foot {
  text-align: center;
  padding: 16px 0;
}
</style>
