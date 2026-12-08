import { http } from './request'
import type { Ledger, Wallet } from './types'

export interface WalletOpPayload {
  userId: number
  amountCents: number
  method: string
  voucherNo: string
  remark: string
  /** 仅平台超管需要指定目标租户 */
  tenantId?: number
}

export const walletsApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Wallet[]>('/wallets', { keyword }),
  recharge: (body: WalletOpPayload) => http.post<Wallet>('/wallet/recharge', body),
  refund: (body: WalletOpPayload) => http.post<Wallet>('/wallet/refund', body),
  // 注：早期这里还有一个 freeze()，调用后端不存在的 /wallet/{id}/freeze 路由，
  // 一调必 404 且返回纯文本导致前端解析失败。现已移除：
  // 冻结额（frozen_cents）由「启动充电预扣」机制自动维护，
  // 人工冻结没有对应的业务语义与后端实现。
  my: () => http.get<Wallet>('/my/wallet'),
  myList: () => http.get<Wallet[]>('/my/wallets'),
}

export const ledgersApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Ledger[]>('/ledgers', { keyword }),
  my: () => http.get<Ledger[]>('/my/ledgers'),
}
