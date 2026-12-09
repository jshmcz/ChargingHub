import { http } from './request'

/** 告警条目。 */
export interface Alert {
  id: number
  tenantId: number
  category: string
  level: string
  deviceNo: string
  title: string
  detail: string
  status: string
  createdAt: string
  ackedAt?: string
  ackedBy?: number
}

/** 站内信。 */
export interface Message {
  id: number
  tenantId: number
  userId: number
  title: string
  body: string
  readAt: string
  createdAt: string
  /** 是否已读（后端按 read_at 是否为空计算） */
  read?: boolean
  /** 收件人手机号 */
  phone?: string
  /** 收件人姓名 */
  name?: string
}

/** 设备远程指令记录。 */
export interface DeviceCommand {
  id: number
  deviceNo: string
  gunCode: string
  command: string
  payload: string
  tradeNo: string
  status: string
  error: string
  createdAt: string
  ackedAt: string
  expiresAt: string
}

/** 审计日志条目。 */
export interface AuditLog {
  id: number
  tenantId: number
  operatorId: number
  operatorRole: string
  action: string
  target: string
  detail: string
  ip: string
  ua: string
  createdAt: string
}

/** 站内信列表响应。 */
export interface MessageList {
  items: Message[]
  /** 未读条数（当前页内统计） */
  unread: number
}

export const alertsApi = {
  list(params?: { limit?: number; offset?: number; status?: string; level?: string }): Promise<Alert[]> {
    return http.get<Alert[]>('/alerts', params)
  },
  ack(id: number): Promise<boolean> {
    return http.post<boolean>(`/alerts/${id}/ack`)
  },
}

export const messagesApi = {
  list(params?: { limit?: number; offset?: number; unread?: string }): Promise<MessageList> {
    return http.get<MessageList>('/messages', params)
  },
  /**
   * 未读总数（不受分页影响）。
   * 导航栏红点轮询用：只取一个数字，不拉消息正文。
   */
  unreadCount(): Promise<{ unread: number }> {
    return http.get<{ unread: number }>('/messages/unread-count')
  },
  markRead(ids?: number[]): Promise<boolean> {
    return http.post<boolean>('/messages/read', { ids: ids ?? [] })
  },
}

export const deviceCommandsApi = {
  list(params?: { limit?: number; offset?: number; deviceNo?: string }): Promise<DeviceCommand[]> {
    return http.get<DeviceCommand[]>('/device-commands', params)
  },
  /** 向指定桩下发远程指令（REBOOT / PARAM）。 */
  send(pileId: number, command: string): Promise<boolean> {
    return http.post<boolean>(`/piles/${pileId}/command`, { command })
  },
}

export const auditLogsApi = {
  list(params?: { limit?: number; offset?: number; action?: string }): Promise<AuditLog[]> {
    return http.get<AuditLog[]>('/audit-logs', params)
  },
}
