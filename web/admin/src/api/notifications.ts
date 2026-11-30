import { http } from './request'
import type { Notification } from './types'

export const notificationsApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Notification[]>('/notifications', { keyword }),
}
