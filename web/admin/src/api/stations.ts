import { http } from './request'
import type { Station } from './types'

export interface StationInput {
  tenantId?: number
  name: string
  address: string
  areaCode?: string
  areaName?: string
  defaultStartTime: string
  startThresholdCents: number
  stopThresholdCents: number
  warnThresholdCents: number
  settlementTimeoutHours: number
}

export const stationsApi = {
  /** keyword 按场站名称、地址、区域或所属租户模糊查询 */
  list: (keyword?: string) => http.get<Station[]>('/stations', { keyword }),
  create: (body: StationInput) => http.post<Station>('/stations', body),
  update: (id: number, body: StationInput) => http.put<Station>(`/stations/${id}`, body),
}
