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
  freeze: (userId: number, frozen: boolean) => http.post<Wallet>(`/wallet/${userId}/freeze`, { frozen }),
  my: () => http.get<Wallet>('/my/wallet'),
  myList: () => http.get<Wallet[]>('/my/wallets'),
}

export const ledgersApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Ledger[]>('/ledgers', { keyword }),
  my: () => http.get<Ledger[]>('/my/ledgers'),
}
