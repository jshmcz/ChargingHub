/** 金额在接口中是分，展示时转为元。 */
export function formatCents(cents?: number): string {
  return `¥${((cents ?? 0) / 100).toFixed(2)}`
}

export function centsToYuan(cents?: number): number {
  return Number(((cents ?? 0) / 100).toFixed(2))
}

export function yuanToCents(yuan: number | string): number {
  const value = typeof yuan === 'string' ? Number(yuan) : yuan
  return Math.round((Number.isFinite(value) ? value : 0) * 100)
}

export function formatDate(value?: string): string {
  if (!value) return '-'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', { hour12: false })
}

const ROLE_TEXT: Record<string, string> = {
  super: '平台超管',
  tenant_admin: '租户管理员',
  operator: '租户管理员', // operator 已并入 tenant_admin
  user: '充电用户',
}

/** 资金流水类型中文名 */
const LEDGER_KIND_TEXT: Record<string, string> = {
  recharge: '充值',
  refund: '退款',
  charge: '充电扣费',
  consume: '充电消费',
  settle: '结算',
}

export function ledgerKindText(kind?: string): string {
  return LEDGER_KIND_TEXT[kind || ''] || kind || '其他'
}

/** 通知事件中文名 */
const NOTIFY_EVENT_TEXT: Record<string, string> = {
  reserved: '预约成功',
  reservation_cancelled: '预约取消',
  reservation_failed: '预约失败',
  charge_started: '充电启动',
  settled: '充电结算',
  low_balance: '余额预警',
  auto_stopped: '自动停止',
  recharge: '钱包充值',
  refund: '钱包退款',
}

export function notifyEventText(event?: string): string {
  return NOTIFY_EVENT_TEXT[event || ''] || event || '通知'
}

export function roleText(role?: string): string {
  return ROLE_TEXT[role || ''] || role || '未知'
}

export type RoleTagType = 'primary' | 'success' | 'info' | 'warning' | 'danger'

export function roleTagType(role?: string): RoleTagType {
  if (role === 'super') return 'danger'
  if (role === 'tenant_admin') return 'success'
  if (role === 'operator') return 'primary'
  return 'info'
}
