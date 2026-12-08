import { get, post } from './request'
import type { Order } from './types'

export interface GunByToken {
  gunId: number
  pileId: number
  gunNo: number
  gunCode: string
  status: string
  deviceNo: string
  stationId: number
  stationName: string
  stationAddress: string
  /** 可用余额（分）= 账面余额 - 已预扣冻结 */
  balanceCents: number
  /** 账面余额（分） */
  totalBalanceCents?: number
  /** 已被预扣冻结的金额（分） */
  frozenCents?: number
}

export const chargeApi = {
  /** 扫码后按枪令牌定位到具体枪 */
  gunByToken(token: string): Promise<GunByToken> {
    return get<GunByToken>('/gun/by-token', { token })
  },

  /** 立即启动，服务端校验余额 >= 场站 startThresholdCents */
  start(gunId: number): Promise<Order> {
    return post<Order>('/charge/start', { gunId })
  },

  /** 停止 charging 中的订单 */
  stop(gunId: number): Promise<Order> {
    return post<Order>('/charge/stop', { gunId })
  },
}
