/**
 * 距离计算工具。
 *
 * 场站按「离用户最近」排序是刚需 —— 用户打开 App 想找的是身边能充上电的桩，
 * 而不是按 ID 或名称排出来的随机顺序。
 *
 * 为什么用 Haversine 而不是欧氏距离：
 * 经纬度是球面上的角度，直接当平面坐标算距离，
 * 在高纬度地区误差可达 30% 以上，会把 2 公里的桩排到 20 公里后面。
 */

/** 地球平均半径（米）。 */
const EARTH_RADIUS_M = 6371008.8

/** 角度转弧度 */
function rad(deg: number): number {
  return (deg * Math.PI) / 180
}

/**
 * 计算两点间的球面距离（米）。
 *
 * @param lat1 起点纬度
 * @param lng1 起点经度
 * @param lat2 终点纬度
 * @param lng2 终点经度
 */
export function haversineMeters(
  lat1: number,
  lng1: number,
  lat2: number,
  lng2: number,
): number {
  const dLat = rad(lat2 - lat1)
  const dLng = rad(lng2 - lng1)
  const a =
    Math.sin(dLat / 2) ** 2 +
    Math.cos(rad(lat1)) * Math.cos(rad(lat2)) * Math.sin(dLng / 2) ** 2
  // min(1, ...) 防止浮点误差让 a 略大于 1 导致 asin 越界。
  const c = 2 * Math.atan2(Math.sqrt(Math.min(1, a)), Math.sqrt(Math.max(0, 1 - a)))
  return EARTH_RADIUS_M * c
}

/**
 * 距离的中文展示。
 *
 * 小于 1 公里按米显示（"350 米"），否则按公里保留 1 位小数（"3.2 公里"）。
 */
export function formatDistance(meters: number | null | undefined): string {
  if (meters === null || meters === undefined || !Number.isFinite(meters)) return '-'
  if (meters < 1000) return `${Math.round(meters)} 米`
  return `${(meters / 1000).toFixed(1)} 公里`
}
