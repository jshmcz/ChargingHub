import { http } from './request'
import type { Order } from './types'

export const ordersApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Order[]>('/orders', { keyword }),
  settle: (id: number) => http.post<Order>(`/orders/${id}/settle`),
  my: () => http.get<Order[]>('/my/orders'),
}
