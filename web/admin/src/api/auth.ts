import { http } from './request'
import type { LoginResult, MeResult } from './types'

export interface LoginPayload {
  username: string
  password: string
  deviceId: string
  tenantId?: number
}

export const authApi = {
  login: (payload: LoginPayload) => http.post<LoginResult>('/login', payload),
  me: () => http.get<MeResult>('/me'),
  logout: () => http.post<null>('/logout'),
  /**
   * 自助改密：需校验原密码，成功后当前账号的全部会话失效需重新登录。
   */
  changePassword: (oldPassword: string, newPassword: string) =>
    http.put<boolean>('/me/password', { oldPassword, newPassword }),
}
