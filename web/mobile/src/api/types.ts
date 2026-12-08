/** 严格对应 docs/API.md，金额单位一律为分，时间为 ISO 8601 字符串 */

export type Role = 'super' | 'tenant_admin' | 'operator' | 'user'

export interface UserInfo {
  id: number
  phone: string
  email: string
  name: string
  status?: string
  role?: Role
  tenantId?: number | null
  tenantName?: string
  balanceCents?: number
}

export interface LoginResult {
  token: string
  role: Role
  tenantId: number | null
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
  id: number
  gunNo?: number | string
  no?: number | string
  name?: string
  gunCode?: string
  qrToken?: string
  status: GunStatus
  stationId?: number
  pileId?: number
  deviceNo?: string
  /** 所属桩是否处于运营启用状态，false 时该枪不可启动充电 */
  pileEnabled?: boolean
}

export interface Pile {
  id: number
  stationId?: number
  deviceNo?: string
  gunCount?: number
  /** 设备连通状态，由心跳自动维护：pending 未接入 / online 在线 / offline 离线 */
  status?: string
  /** 运营启用开关：false 表示该桩已停用，拒绝新的充电启动 */
  enabled?: boolean
  notifyEnabled?: boolean
  guns?: Gun[]
}

export interface Station {
  id: number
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
  /** 启动充电时预扣冻结的金额（分），0 = 不预扣 */
  preAuthCents?: number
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
  stationId: number
  gunCount: number
  notifyEnabled?: boolean
}

export interface Wallet {
  id?: number
  userId?: number
  tenantId?: number
  tenantName?: string
  name?: string
  phone?: string
  balanceCents: number
  /** 已被「启动充电」预扣冻结的金额（分） */
  frozenCents?: number
  /** 可用余额（分）= balanceCents - frozenCents */
  availableCents?: number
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
  id: number
  userId?: number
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
  operatorId?: number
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
  id: number
  stationId: number
  gunId: number
  gunCode?: string
  userId?: number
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
  id: number
  orderNo?: string
  stationId?: number
  stationName?: string
  gunId?: number
  gunCode?: string
  userId?: number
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
  /** 桩端交易流水号（32 位），与桩屏显示一致 */
  tradeNo?: string
}

export interface Notification {
  id: number
  /** 事件类型，如 reservation_created / charge_started / settled / recharge */
  event?: string
  /** 通知标题 */
  subject?: string
  /** 通知正文 */
  body?: string
  status?: string
  /** 发送失败时的错误信息 */
  error?: string
  name?: string
  phone?: string
  gunCode?: string
  sentAt?: string
  createdAt?: string
}

export interface Tenant {
  id: number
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
