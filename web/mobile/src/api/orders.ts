import { get, post } from './request'
import type { ChargingStatus, Order } from './types'

export const orderApi = {
  mine(): Promise<Order[]> {
    return get<Order[]>('/my/orders')
  },

  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list(keyword?: string): Promise<Order[]> {
    return get<Order[]>('/orders', { keyword })
  },

  /**
   * 轮询用：当前充电中的订单 + 钱包余额。
   * 静默模式 —— 轮询失败不该每 5 秒弹一次 toast。
   */
  charging(): Promise<ChargingStatus> {
    return get<ChargingStatus>('/my/charging', undefined, { silent: true })
  },

  /** 手动结算：pending_settle -> settled */
  settle(id: number): Promise<Order> {
    return post<Order>(`/orders/${id}/settle`)
  },
}
