import { get, post, put } from './request'
import type { Role, SmtpConfig, Tenant, UserInfo } from './types'

export interface CreateUserPayload {
  phone: string
  email: string
  password: string
  name: string
  role?: Role
  tenantId?: number
}

export interface UpdateUserPayload {
  status: string
  // 姓名与邮箱是全局字段，后端只允许平台超管修改；
  // 租户管理员必须省略这两个字段，否则整单 403。
  email?: string
  name?: string
}

export const adminApi = {
  users(keyword?: string): Promise<UserInfo[]> {
    return get<UserInfo[]>('/users', { keyword })
  },

  createUser(payload: CreateUserPayload): Promise<UserInfo> {
    return post<UserInfo>('/users', payload)
  },

  updateUser(id: number, payload: UpdateUserPayload): Promise<UserInfo> {
    return put<UserInfo>(`/users/${id}`, payload)
  },

  /**
   * 重置指定用户口令，成功后该用户全部会话失效。
   * 超管可重置任意用户；租户管理员仅可重置本租户独占的用户。
   */
  resetPassword(id: number, newPassword: string): Promise<boolean> {
    return post<boolean>(`/users/${id}/password`, { newPassword })
  },

  tenants(): Promise<Tenant[]> {
    return get<Tenant[]>('/tenants')
  },

  // 建租户必须同时给出管理员手机号与初始密码：
  // 后端 createTenant 强制要求这两项（否则建出来的租户没有管理员、无人能登录）。
  // 早期这里只声明 name/status，一调必 400。
  createTenant(payload: { name: string; adminPhone: string; adminPassword: string; status?: string }): Promise<Tenant> {
    return post<Tenant>('/tenants', payload)
  },

  updateTenant(id: number, payload: { name: string; status: string }): Promise<Tenant> {
    return put<Tenant>(`/tenants/${id}`, payload)
  },

  smtp(tenantId?: number): Promise<SmtpConfig> {
    return get<SmtpConfig>('/smtp', { tenantId })
  },

  updateSmtp(payload: SmtpConfig, tenantId?: number): Promise<SmtpConfig> {
    return put<SmtpConfig>(`/smtp${tenantId ? `?tenantId=${tenantId}` : ''}`, payload)
  },
}
