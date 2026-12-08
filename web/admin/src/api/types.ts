/** docs/API.md v1 中的实体类型。金额字段单位均为分。 */

export type Role = 'super' | 'tenant_admin' | 'operator' | 'user'
export type Encryption = 'none' | 'ssl' | 'starttls'

/** 状态码取值文档未明确列出，使用 string 以兼容服务端定义。 */
export type Status = string

export type OrderStatus = 'charging' | 'pending_settle' | 'settled' | string
export type ReservationStatus = 'pending' | 'active' | 'cancelled' | 'completed' | string
export type GunStatus = 'idle' | 'reserved' | 'charging' | 'offline' | string
/**
 * 桩的设备连通状态（由设备心跳自动维护，运营不可手工设置）：
 * pending 从未接入 / online 心跳正常 / offline 心跳超时。
 */
export type PileStatus = 'pending' | 'online' | 'offline' | string
export type LedgerType = 'recharge' | 'refund' | 'charge' | 'settle' | string

export interface LoginUser {
  id: number
  phone: string
  email: string
  name: string
}

export interface LoginResult {
  token: string
  role: Role
  tenantId: number | null
  user: LoginUser
}

export interface MeResult {
  role: Role
  tenantId: number | null
  user: LoginUser
}

export interface Tenant {
  id: number
  name: string
  status: Status
  createdAt?: string
}

export interface User {
  id: number
  phone: string
  email: string
  name: string
  role?: Role
  tenantId?: number | null
  tenantName?: string
  status?: Status
  balanceCents?: number
  createdAt?: string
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
  priceCentsPerKwh?: number
  serviceFeeCentsPerKwh?: number
  lossPercent?: number
  /** 分时场站当前时段实际执行的价格（后端按北京时间计算） */
  currentPriceCentsPerKwh?: number
  currentServiceFeeCentsPerKwh?: number
  currentPeriodName?: string
  tariffMode?: 'flat' | 'tou'
  /** 启动充电时预扣冻结的金额（分），0 = 不预扣 */
  preAuthCents?: number
  /** 本场站允许的最大透支额度（分），0 = 用全局默认 */
  maxOverdraftCents?: number
  createdAt?: string
}

export interface Gun {
  id: number
  pileId: number
  stationId: number
  gunNo: number
  gunCode?: string
  qrToken?: string
  status: GunStatus
}

export interface Pile {
  id: number
  stationId: number
  deviceNo: string
  /** 设备连通状态，由心跳自动维护 */
  status: PileStatus
  /** 运营启用开关：false 表示该桩已停用，拒绝新的充电启动 */
  enabled?: boolean
  notifyEnabled?: boolean
  stationName?: string
  tenantName?: string
  tenantId?: number
  gunCount?: number
  guns?: Gun[]
  createdAt?: string
}

export interface Wallet {
  id: number
  userId: number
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

export interface Ledger {
  id: number
  userId: number
  name?: string
  phone?: string
  amountCents: number
  balanceAfter?: number
  kind?: LedgerType
  type: LedgerType
  bizNo?: string
  method: string
  voucherNo: string
  remark: string
  createdAt?: string
  operatorId?: number
  operatorName?: string
  operatorPhone?: string
}

export interface Reservation {
  id: number
  userId: number
  name?: string
  phone?: string
  stationId: number
  stationName?: string
  gunId: number
  gunCode?: string
  startTime: string
  status: ReservationStatus
  createdAt?: string
}

export interface Order {
  id: number
  userId: number
  name?: string
  phone?: string
  stationId: number
  stationName?: string
  gunId: number
  gunCode?: string
  status: OrderStatus
  amountCents: number
  energyWh?: number
  meteredEnergyWh?: number
  billedEnergyWh?: number
  lossPercent?: number
  energyFeeCents?: number
  serviceFeeCents?: number
  tariffDetail?: {
    mode?: string
    meteredEnergyWh?: number
    billedEnergyWh?: number
    lossPercent?: number
    lossEnergyWh?: number
    energyFeeCents?: number
    serviceFeeCents?: number
    segments?: { period: string; from: string; to: string; energyWh: number; billedEnergyWh?: number; energyFeeCents: number; serviceFeeCents: number }[]
  }
  startTime?: string
  endTime?: string
  settleAt?: string
  createdAt?: string
  /** 桩端交易流水号（32 位），与桩屏显示一致，用于人工对账 */
  tradeNo?: string
}

export interface SmtpConfig {
  host: string
  port: number
  username: string
  password: string
  from: string
  encryption: Encryption
  enabled: boolean
}

export interface Notification {
  id: number
  event: string
  name?: string
  phone?: string
  gunCode?: string
  subject: string
  body: string
  status: string
  error?: string
  sentAt?: string
  createdAt?: string
}

/** 统一响应包装 */
export interface ApiResponse<T> {
  code: number
  message: string
  data: T
}
