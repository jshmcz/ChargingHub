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

/**
 * 充电枪业务状态（与后端 guns.status 严格一致）：
 * idle 空闲 / charging 充电中 / fault 桩端上报了硬件故障。
 *
 * 早期这里还列了 available / reserved / offline —— 后端从不写入这些值，
 * 是凭想象加的枚举。结果是前端为它们写了永远走不到的分支，
 * 而真正需要的 fault 态反而没有：桩端报了故障，H5 仍显示「空闲」。
 */
export type GunStatus = 'idle' | 'charging' | 'fault' | string

export interface Gun {
  id: number
  gunNo?: number | string
  no?: number | string
  name?: string
  gunCode?: string
  /**
   * 二维码令牌。**后端列表接口不返回**（只在按需下载二维码时用），
   * 保留字段仅为兼容旧代码；不要拿它当业务标识。
   */
  qrToken?: string
  status: GunStatus
  stationId?: number
  pileId?: number
  deviceNo?: string
  /** 所属桩是否处于运营启用状态，false 时该枪不可启动充电 */
  pileEnabled?: boolean
  /** 桩端上报的原始枪状态字节（如 0x01 = 充电中），十六进制字符串 */
  deviceStatus?: string
  /** 桩端上报的硬件故障码，0x00 表示无故障 */
  faultCode?: string
  /**
   * 所属桩的运维状态（人工标记）：normal / fault / maintenance。
   * fault 与 maintenance 时该枪不可启动充电。
   */
  maintenanceStatus?: PileMaintenanceStatus
  /** 运维状态中文说明（后端下发） */
  maintenanceText?: string
  /** 所属桩的额定功率（kW），0 表示未登记 */
  ratedPowerKw?: number
  /** 所属桩健康度评分 0~100 */
  health?: number
  /** 所属桩固件版本 */
  firmwareVersion?: string
}

/**
 * 桩的运维状态（**人工标记**），与设备连通状态完全解耦。
 *
 * 设备在线不代表桩能用：枪线接、计费板故障这类问题设备侧看不出来，
 * 只有现场知道 —— 所以需要一个人工标记位。
 */
export type PileMaintenanceStatus = 'normal' | 'fault' | 'maintenance' | string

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
  /** 固件版本（桩端 0x01 登录帧上报） */
  firmwareVersion?: string
  /** 桩健康度评分 0~100，越低越需要巡检 */
  health?: number
  /** 累计硬件故障上报次数 */
  faultCount?: number
  /** 最近一次故障描述 */
  faultNote?: string
  /** 运维状态（人工标记）：normal 正常 / fault 故障 / maintenance 检修中 */
  maintenanceStatus?: PileMaintenanceStatus
  /** 运维状态中文说明（后端下发） */
  maintenanceText?: string
  /** 额定功率（kW），0 表示未登记 */
  ratedPowerKw?: number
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
  /** 起步价（分）：电费保底，0 = 不启用 */
  minFeeCents?: number
  /** 封顶价（分）：单笔订单电费上限，0 = 不封顶 */
  maxFeeCents?: number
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
  /** 场站联系电话 */
  contactPhone?: string
  /** 营业时间，如 "08:00-22:00"；空 = 全天开放 */
  businessHours?: string
  /** 经度（WGS84） */
  lng?: number
  /** 纬度（WGS84） */
  lat?: number
  /** 免单时长（分钟）：订单前 N 分钟免电费，0 = 不免单 */
  freeMinutes?: number
  /** 起步价（分）：电费保底，0 = 不启用 */
  minFeeCents?: number
  /** 封顶价（分）：单笔订单电费上限，0 = 不封顶 */
  maxFeeCents?: number
  periods: TariffPeriodInput[]
}

export interface PilePayload {
  stationId: number
  gunCount: number
  notifyEnabled?: boolean
  /** 额定功率（kW），0 表示未登记 */
  ratedPowerKw?: number
  /** 运维状态（人工标记）：normal / fault / maintenance */
  maintenanceStatus?: PileMaintenanceStatus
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
  /**
   * 实时金额（分）：充电中按当前电量算出的实时预估账单，
   * 订单结算后等于最终账单金额。充电页展示「已花费多少」读这个字段。
   */
  liveAmountCents?: number
  /** 本单累计已从钱包扣走的金额（分），实时扣减的入账进度 */
  realtimePaidCents?: number
}

/** GET /my/charging 的响应：充电中的订单 + 钱包余额 */
export interface ChargingStatus {
  orders: Order[]
  /** 账面余额（分） */
  balanceCents: number
  /** 预扣冻结（分） */
  frozenCents: number
  /** 可用余额（分）= 账面余额 - 冻结 */
  availableCents: number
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
