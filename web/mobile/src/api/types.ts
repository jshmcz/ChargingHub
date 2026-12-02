/** 严格对应 docs/API.md，金额单位一律为分，时间为 ISO 8601 字符串 */

export type Role = 'super' | 'tenant_admin' | 'operator' | 'user'

export interface UserInfo {
  id: string
  phone: string
  email: string
  name: string
  status?: string
  role?: Role
  tenantId?: string | null
  balanceCents?: number
}

export interface LoginResult {
  token: string
  role: Role
  tenantId: string | null
  user: UserInfo
}

export type MeResult = Omit<LoginResult, 'token'>

export type GunStatus =
  | 'available'
  | 'idle'
  | 'charging'
  | 'reserved'
  | 'offline'
  | 'fault'
  | string

export interface Gun {
  id: string
  gunNo?: number | string
  no?: number | string
  name?: string
  gunCode?: string
  qrToken?: string
  status: GunStatus
  stationId?: string
  pileId?: string
  deviceNo?: string
}

export interface Pile {
  id: string
  stationId?: string
  deviceNo?: string
  gunCount?: number
  status?: string
  notifyEnabled?: boolean
  guns?: Gun[]
}

export interface Station {
  id: string
  name: string
  address: string
  areaCode?: string
  areaName?: string
  defaultStartTime: string
  startThresholdCents: number
  stopThresholdCents: number
  warnThresholdCents: number
  settlementTimeoutHours: number
  status?: string
  /** 计费模式：flat 单一电价 / tou 分时电价 */
  tariffMode?: 'flat' | 'tou'
  /** 默认电价（分/度） */
  priceCentsPerKwh?: number
  /** 默认服务费（分/度） */
  serviceFeeCentsPerKwh?: number
  /** 损耗率（%），计费电量 = 表计电量 × (1 + 损耗率) */
  lossPercent?: number
  /** 分时场站当前时段实际价格（后端按北京时间计算） */
  currentPriceCentsPerKwh?: number
  currentServiceFeeCentsPerKwh?: number
  currentPeriodName?: string
  piles?: Pile[]
  guns?: Gun[]
  availableGuns?: number
  totalGuns?: number
}

/** 一个分时段资费，金额单位均为 分/度 */
export interface TariffPeriodInput {
  name: string
  start: string
  end: string
  priceCentsPerKwh: number
  serviceCentsPerKwh: number
}

/** GET /stations/{id}/tariffs 返回 */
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

/** 结算明细中的一个计费段 */
export interface ChargeSegment {
  period: string
  from: string
  to: string
  energyWh: number
  billedEnergyWh?: number
  energyFeeCents: number
  serviceFeeCents: number
}

/** 订单结算明细（存入 tariff_detail） */
export interface ChargeBreakdown {
  energyFeeCents: number
  serviceFeeCents: number
  mode: string
  meteredEnergyWh?: number
  billedEnergyWh?: number
  lossPercent?: number
  lossEnergyWh?: number
  segments?: ChargeSegment[]
}

export interface StationPayload {
  name: string
  address: string
  areaCode: string
  areaName: string
  defaultStartTime: string
  startThresholdCents: number
  stopThresholdCents: number
  warnThresholdCents: number
  settlementTimeoutHours: number
  priceCentsPerKwh: number
  serviceFeeCentsPerKwh: number
  lossPercent?: number
  tariffMode: 'flat' | 'tou'
  periods: TariffPeriodInput[]
}

export interface PilePayload {
  stationId: string
  gunCount: number
  notifyEnabled?: boolean
}

export interface Wallet {
  id?: string
  userId?: string
  tenantId?: string
  tenantName?: string
  name?: string
  phone?: string
  balanceCents: number
  status?: string
  frozen?: boolean
}

export type LedgerType =
  | 'recharge'
  | 'refund'
  | 'consume'
  | 'settle'
  | string

export interface Ledger {
  id: string
  userId?: string
  type?: LedgerType
  kind?: LedgerType
  amountCents: number
  balanceCents?: number
  method?: string
  voucherNo?: string
  remark?: string
  createdAt?: string
  createTime?: string
  name?: string
  phone?: string
  operatorId?: string
  operatorName?: string
  operatorPhone?: string
}

export type ReservationStatus =
  | 'pending'
  | 'active'
  | 'completed'
  | 'cancelled'
  | 'expired'
  | string

export interface Reservation {
  id: string
  stationId: string
  gunId: string
  gunCode?: string
  userId?: string
  name?: string
  phone?: string
  startAt: string
  status: ReservationStatus
  stationName?: string
  stationAddress?: string
  gunNo?: number | string
  createdAt?: string
  expireAt?: string
}

export type OrderStatus =
  | 'charging'
  | 'pending_settle'
  | 'settled'
  | 'stopped'
  | 'cancelled'
  | string

export interface Order {
  id: string
  orderNo?: string
  stationId?: string
  stationName?: string
  gunId?: string
  gunCode?: string
  userId?: string
  name?: string
  phone?: string
  status: OrderStatus
  amountCents?: number
  /** 电费（分） */
  energyFeeCents?: number
  /** 服务费（分） */
  serviceFeeCents?: number
  /** 分时段计费明细 */
  tariffDetail?: ChargeBreakdown | null
  energyWh?: number
  meteredEnergyWh?: number
  billedEnergyWh?: number
  lossPercent?: number
  energyKwh?: number
  startTime?: string
  startAt?: string
  endTime?: string
  endAt?: string
  createdAt?: string
  settledAt?: string
}

export interface Notification {
  id: string
  title?: string
  content?: string
  type?: string
  channel?: string
  status?: string
  sentAt?: string
  createdAt?: string
  userId?: string
}

export interface Tenant {
  id: string
  name: string
  status?: string
  createdAt?: string
}

export interface SmtpConfig {
  host: string
  port: number
  username: string
  password: string
  from: string
  encryption: 'none' | 'ssl' | 'starttls'
  enabled: boolean
}
