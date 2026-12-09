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
  /** 场站联系电话 */
  contactPhone?: string
  /** 营业时间，如 "08:00-22:00"；空 = 全天开放 */
  businessHours?: string
  /** 经度（WGS84），与纬度同时为 0 表示未配置坐标 */
  lng?: number
  /** 纬度（WGS84） */
  lat?: number
  /** 免单时长（分钟）：订单前 N 分钟免电费，0 = 不免单 */
  freeMinutes?: number
  /** 起步价（分）：电费低于此值按此值收取，0 = 不启用 */
  minFeeCents?: number
  /** 封顶价（分）：单笔订单电费上限，0 = 不封顶 */
  maxFeeCents?: number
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
  /** 删除场站。场站下仍有桩/枪/订单时后端返回 409。 */
  remove: (id: number) => http.delete<boolean>(`/stations/${id}`),
}
