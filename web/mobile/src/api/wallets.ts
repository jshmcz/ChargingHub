import { get, post } from './request'
import type { Ledger, Wallet } from './types'

export interface WalletMutationPayload {
  userId: number
  amountCents: number
  method: string
  voucherNo?: string
  remark?: string
  /** 仅平台超管需要指定目标租户 */
  tenantId?: number
}

export const walletApi = {
  myWallet(): Promise<Wallet> {
    return get<Wallet>('/my/wallet')
  },

  myWallets(): Promise<Wallet[]> {
    return get<Wallet[]>('/my/wallets')
  },

  myLedgers(): Promise<Ledger[]> {
    return get<Ledger[]>('/my/ledgers')
  },

  /** keyword 按姓名或手机号模糊查询（权限范围由服务端控制） */
  list(keyword?: string): Promise<Wallet[]> {
    return get<Wallet[]>('/wallets', { keyword })
  },

  /**
   * 查询资金流水。
   * keyword 是姓名/手机号模糊匹配，会命中同名用户；
   * 需要精确到某人时务必传 userId（服务端支持两者同时传）。
   */
  ledgers(keyword?: string, userId?: number): Promise<Ledger[]> {
    return get<Ledger[]>('/ledgers', { keyword, userId })
  },

  recharge(payload: WalletMutationPayload): Promise<Wallet> {
    return post<Wallet>('/wallet/recharge', payload)
  },

  refund(payload: WalletMutationPayload): Promise<Wallet> {
    return post<Wallet>('/wallet/refund', payload)
  },
}
