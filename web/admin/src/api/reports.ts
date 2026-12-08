import { http } from './request'

export interface DashboardStats {
  today: { orders: number; revenueCents: number; energyWh: number; settledOrders: number }
  month: { orders: number; revenueCents: number; energyWh: number; settledOrders: number }
  total: { orders: number }
  running: { chargingOrders: number; pendingSettleOrders: number; activeReservations: number }
  devices: { piles: number; online: number; offline: number; pending: number }
  wallet: { totalBalanceCents: number; frozenCents: number; userCount: number }
  trend: Array<{ date: string; orders: number; revenueCents: number; energyWh: number }>
}

export interface OrdersReportRow {
  key: string
  name?: string
  phone?: string
  orders: number
  energyWh: number
  amountCents: number
  energyFeeCents: number
  serviceFeeCents: number
  settledOrders: number
  chargingOrders: number
}

export interface OrdersReport {
  groupBy: 'day' | 'user' | 'station'
  label: string
  rows: OrdersReportRow[]
}

export interface ReconciliationRow {
  tenantId: number
  tenantUserId: number
  userId: number
  name: string
  phone: string
  rechargeCents: number
  refundCents: number
  consumeCents: number
  derivedBalanceCents: number
  balanceCents: number
  frozenCents: number
  /** 实际余额 - 流水推导余额。非 0 即为账实不符。 */
  diffCents: number
}

export interface ReconciliationReport {
  summary: { rechargeCents: number; refundCents: number; consumeCents: number; netCents: number }
  rows: ReconciliationRow[]
}

export type DateRange = Record<string, string | undefined>

function stamp(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}`
}

export const reportsApi = {
  /** 看板聚合指标（不受列表接口 LIMIT 影响）。 */
  stats(): Promise<DashboardStats> {
    return http.get<DashboardStats>('/dashboard/stats')
  },

  /** 订单报表：按天 / 用户 / 场站聚合。 */
  orders(groupBy: 'day' | 'user' | 'station', range?: DateRange): Promise<OrdersReport> {
    return http.get<OrdersReport>('/reports/orders', { groupBy, ...range })
  },

  /** 资金对账报表：流水推导余额 vs 实际余额。 */
  reconciliation(range?: DateRange): Promise<ReconciliationReport> {
    return http.get<ReconciliationReport>('/reports/reconciliation', range)
  },

  /** 导出订单明细 CSV。 */
  exportOrders(range?: DateRange): Promise<void> {
    return http.download('/orders/export', `orders-${stamp()}.csv`, range)
  },

  /** 导出资金流水 CSV。 */
  exportLedgers(range?: DateRange): Promise<void> {
    return http.download('/ledgers/export', `ledgers-${stamp()}.csv`, range)
  },

  /** 导出资金对账 CSV。 */
  exportReconciliation(range?: DateRange): Promise<void> {
    return http.download('/reports/reconciliation/export', `reconciliation-${stamp()}.csv`, range)
  },
}
