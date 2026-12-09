/** 生成 UUID v4，优先使用浏览器原生实现。 */
export function genUuid(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (char) => {
    const random = (Math.random() * 16) | 0
    const value = char === 'x' ? random : (random & 0x3) | 0x8
    return value.toString(16)
  })
}

// 与 H5 端共用同一个 key：两端同源部署时（PC 在 /、H5 在 /m/），
// 不同 key 会导致同一浏览器登录两端生成两个 deviceId，
// 登录互踢策略（DELETE sessions WHERE device_id<>?）会把另一端踢下线。
const DEVICE_KEY = 'ch_device_id'

/** 设备 ID 持久化：不存在则生成，用于登录会话互踢策略。 */
export function getOrCreateDeviceId(): string {
  let deviceId = localStorage.getItem(DEVICE_KEY)
  if (!deviceId) {
    deviceId = genUuid()
    localStorage.setItem(DEVICE_KEY, deviceId)
  }
  return deviceId
}
