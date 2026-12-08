import { get, post } from './request'
import type { Order } from './types'

export const orderApi = {
  mine(): Promise<Order[]> {
    return get<Order[]>('/my/orders')
  },

  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list(keyword?: string): Promise<Order[]> {
    return get<Order[]>('/orders', { keyword })
  },

  /** 手动结算：pending_settle -> settled */
  settle(id: number): Promise<Order> {
    return post<Order>(`/orders/${id}/settle`)
  },
}
