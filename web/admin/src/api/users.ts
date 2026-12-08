import { http } from './request'
import type { Role, Status, User } from './types'

export interface CreateUserPayload {
  phone: string
  email: string
  password: string
  name: string
  /** 仅超管创建租户管理员时需要 */
  role?: Role
  tenantId?: number | string
  /** 跨租户复用同手机号时的完整手机号二次确认 */
  confirmPhone?: string
}

export interface UpdateUserPayload {
  status: Status
  // 姓名与邮箱是 users 表的全局字段（所有租户共享），后端只允许平台超管修改。
  // 因此对非超管而言这两个字段必须省略 —— 提交了会被后端整单拒绝（403）。
  email?: string
  name?: string
}

export const usersApi = {
  list: (keyword?: string) => http.get<User[]>('/users', { keyword }),
  create: (body: CreateUserPayload) => http.post<User>('/users', body),
  update: (id: number, body: UpdateUserPayload) => http.put<User>(`/users/${id}`, body),
  /**
   * 重置指定用户口令，成功后该用户全部会话失效。
   * 超管可重置任意用户；租户管理员仅可重置本租户独占的用户。
   */
  resetPassword: (id: number, newPassword: string) =>
    http.post<boolean>(`/users/${id}/password`, { newPassword }),
}
