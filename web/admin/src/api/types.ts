/** docs/API.md v1 中的实体类型。金额字段单位均为分。 */

export type Role = 'super' | 'tenant_admin' | 'operator' | 'user'
export type Encryption = 'none' | 'ssl' | 'starttls'

/** 状态码取值文档未明确列出，使用 string 以兼容服务端定义。 */
export type Status = string

export type OrderStatus = 'charging' | 'pending_settle' | 'settled' | string
export type ReservationStatus = 'pending' | 'active' | 'cancelled' | 'completed' | string
/**
 * 充电枪业务状态（与后端 guns.status 严格一致）：
 * idle 空闲 / charging 充电中 / fault 桩端上报了硬件故障。
 *
 * 早期这里还列了 available / reserved / offline —— 那三个后端从不写入，
 * 是凭想象加的枚举值。后果是前端为它们写了永远走不到的分支，
 * 真正需要的 fault 态反而没有，桩端报了故障后台仍显示「正常」。
 */
export type GunStatus = 'idle' | 'charging' | 'fault' | string
/**
 * 桩的设备连通状态（由设备心跳自动维护，运营不可手工设置）：
 * pending 从未接入 / online 心跳正常 / offline 心跳超时。
 */
export type PileStatus = 'pending' | 'online' | 'offline' | string

/**
 * 桩的运维状态（**人工标记**），与 PileStatus（设备连通状态）完全解耦。
 *
 * 设备在线不代表桩能用：枪线接、计费板故障这类问题设备侧完全看不出来，
 * 只有现场知道 —— 所以需要一个人工标记位。
 */
export type PileMaintenanceStatus = 'normal' | 'fault' | 'maintenance' | string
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
  createdAt?: string
}

export interface Gun {
  id: number
  pileId: number
  stationId: number
  gunNo: number
  gunCode?: string
  /**
   * 二维码令牌。**后端不返回**（只在按需下载二维码时用），
   * 保留字段仅为兼容旧代码；不要拿它当业务标识。
   */
  qrToken?: string
  status: GunStatus
  /** 桩端上报的原始枪状态字节（如 0x01 = 充电中），十六进制字符串 */
  deviceStatus?: string
  /** 桩端上报的硬件故障码，0x00 表示无故障 */
  faultCode?: string
  /** 最近一次收到该枪遥测上报的时间 */
  lastReportAt?: string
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
  /** 固件版本（桩端 0x01 登录帧上报） */
  firmwareVersion?: string
  /** 桩健康度评分 0~100，越低越需要巡检 */
  health?: number
  /**
   * 运维状态（人工标记），与设备连通状态 status 完全解耦：
   * normal 正常 / fault 故障 / maintenance 检修中。
   * 故障与检修中的桩拒绝新的充电启动与新预约。
   */
  maintenanceStatus?: PileMaintenanceStatus
  /** 运维状态的中文说明（后端下发） */
  maintenanceText?: string
  /** 额定功率（kW），0 表示未登记 */
  ratedPowerKw?: number
  /** 累计硬件故障上报次数 */
  faultCount?: number
  /** 最近一次故障描述 */
  faultNote?: string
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
  /**
   * 实时金额（分）：充电中按当前电量算出的实时预估账单，
   * 结算后等于最终账单金额。运营看板上用它显示「正在充的单已收多少」。
   */
  liveAmountCents?: number
  /** 本单累计已从钱包扣走的金额（分） */
  realtimePaidCents?: number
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
