import { http } from './request'

/**
 * 桩端上报与平台账面的差异记录。
 *
 * 典型场景：已结算订单的 0x3B 补送电量低于平台账面（表计回退 /
 * 超时结算值偏高），平台资金已落定不再改账，差异落在这里供人工对账。
 */
export interface OrderAnomaly {
  id: number
  orderId: number
  tenantId: number
  deviceNo: string
  reason: string
  /** 桩端上报的总电量（Wh） */
  reportedWh: number
  /** 平台账面电量（Wh） */
  bookedWh: number
  createdAt: string
}

export const anomaliesApi = {
  list(params?: {
    limit?: number
    offset?: number
    orderId?: number
    deviceNo?: string
    reason?: string
  }): Promise<OrderAnomaly[]> {
    return http.get<OrderAnomaly[]>('/anomalies', params)
  },
}
