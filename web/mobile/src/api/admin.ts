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
  email: string
  name: string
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

  createTenant(payload: { name: string; status?: string }): Promise<Tenant> {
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
