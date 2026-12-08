import { getDeviceId } from '@/utils/device'
import { get, post, put } from './request'
import type { LoginResult, MeResult } from './types'

export interface LoginCredentials {
  username: string
  password: string
}

export const authApi = {
  /** POST /api/login，deviceId 本地持久化，不存在时自动生成 UUID */
  login(credentials: LoginCredentials): Promise<LoginResult> {
    return post<LoginResult>('/login', {
      ...credentials,
      deviceId: getDeviceId(),
    })
  },

  me(): Promise<MeResult> {
    return get<MeResult>('/me')
  },

  logout(): Promise<unknown> {
    return post('/logout')
  },

  /**
   * 自助改密：需校验原密码，成功后当前账号的全部会话失效需重新登录。
   */
  changePassword(oldPassword: string, newPassword: string): Promise<boolean> {
    return put<boolean>('/me/password', { oldPassword, newPassword })
  },
}
