import { http } from './request'
import type { Station } from './types'

export interface TariffPeriodInput {
  name: string
  start: string
  end: string
  priceCentsPerKwh: number
  serviceCentsPerKwh: number
}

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
  priceCentsPerKwh?: number
  serviceFeeCentsPerKwh?: number
  lossPercent?: number
  tariffMode?: 'flat' | 'tou'
  /** 启动充电时预扣冻结的金额（分），0 = 不预扣 */
  preAuthCents?: number
  /** 本场站允许的最大透支额度（分），0 = 用系统默认 */
  maxOverdraftCents?: number
  periods?: TariffPeriodInput[]
}

export interface StationTariffs {
  tariffMode: 'flat' | 'tou'
  priceCentsPerKwh: number
  serviceFeeCentsPerKwh: number
  lossPercent?: number
  currentPriceCentsPerKwh?: number
  currentServiceFeeCentsPerKwh?: number
  currentPeriodName?: string
  periods: (TariffPeriodInput & { id: number })[]
}

export const stationsApi = {
  /** keyword 按场站名称、地址、区域或所属租户模糊查询 */
  list: (keyword?: string) => http.get<Station[]>('/stations', { keyword }),
  create: (body: StationInput) => http.post<Station>('/stations', body),
  update: (id: number, body: StationInput) => http.put<Station>(`/stations/${id}`, body),
  tariffs: (id: number) => http.get<StationTariffs>(`/stations/${id}/tariffs`),
}
