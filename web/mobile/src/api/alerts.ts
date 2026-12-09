import { get, post } from './request'

/**
 * 管理端：告警中心 / 站内信 / 设备指令 / 审计日志。
 *
 * 这四块此前只有 PC 端有界面，H5 端完全没有入口 ——
 * 现场运维人员拿手机处理告警时只能登 PC，非常不方便。
 */

export interface Alert {
  id: number
  tenantId: number
  /** 级别：info / warning / error */
  level: string
  /** 分类：pile_offline / settle_overdraft 等 */
  category: string
  title: string
  detail: string
  /** 关联桩号，无关联时为空 */
  deviceNo?: string
  /** open 未处理 / acked 已确认 */
  status: string
  createdAt: string
  ackedAt?: string
  ackedBy?: number
}

export interface Message {
  id: number
  tenantId: number
  userId: number
  title: string
  body: string
  /** 已读时间，空串表示未读 */
  readAt: string
  createdAt: string
  name?: string
  phone?: string
  read?: boolean
}

export interface MessageList {
  items: Message[]
  unread: number
}

export interface DeviceCommand {
  id: number
  deviceNo: string
  gunCode?: string
  /** REBOOT / PARAM 等 */
  command: string
  payload?: string
  tradeNo?: string
  /** pending 待下发 / sent 已下发 / acked 已回执 / failed 失败 / expired 已过期 */
  status: string
  createdAt: string
  ackedAt?: string
  expiresAt?: string
}

export interface AuditLog {
  id: number
  tenantId: number
  /** 操作人 ID */
  operatorId?: number
  /** 操作人角色：super / tenant_admin / operator */
  operatorRole?: string
  action?: string
  target?: string
  detail?: string
  ip?: string
  ua?: string
  createdAt?: string
}

export const alertsApi = {
  list(params?: { status?: string; level?: string }): Promise<Alert[]> {
    return get<Alert[]>('/alerts', params)
  },

  /** 确认告警（标记为已处理） */
  ack(id: number): Promise<boolean> {
    return post<boolean>(`/alerts/${id}/ack`)
  },
}

export const messagesApi = {
  /** 返回 { items, unread }，unread 是当前查询范围内的未读数 */
  list(params?: { unread?: string }): Promise<MessageList> {
    return get<MessageList>('/messages', params)
  },

  /**
   * 未读总数（不受分页影响）。
   * 导航栏红点轮询用：只取一个数字，不拉消息正文。
   */
  unreadCount(): Promise<{ unread: number }> {
    return get<{ unread: number }>('/messages/unread-count')
  },

  /** 不传 ids 表示全部标记已读 */
  markRead(ids?: number[]): Promise<boolean> {
    return post<boolean>('/messages/read', { ids: ids ?? [] })
  },
}

export const deviceCommandsApi = {
  list(params?: { deviceNo?: string }): Promise<DeviceCommand[]> {
    return get<DeviceCommand[]>('/device-commands', params)
  },

  /**
   * 向桩下发远程指令。
   * REBOOT = 远程重启（协议 0x92）；PARAM = 下发计费模型（协议 0x58）。
   * 桩离线时指令会排队，10 分钟内有效。
   */
  send(pileId: number, command: 'REBOOT' | 'PARAM'): Promise<{
    deviceNo: string
    command: string
    delivered: boolean
    message: string
  }> {
    return post(`/piles/${pileId}/command`, { command })
  },
}

export const auditLogsApi = {
  list(params?: { action?: string }): Promise<AuditLog[]> {
    return get<AuditLog[]>('/audit-logs', params)
  },
}
