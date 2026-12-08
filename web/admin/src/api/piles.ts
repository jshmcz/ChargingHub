import { http } from './request'
import type { Gun, Pile } from './types'

export interface PileInput {
  stationId: number
  gunCount: number
  notifyEnabled?: boolean
}

export interface PileResult extends Pile {
  gunCodes?: string[]
  qrTokens?: string[]
}

export const pilesApi = {
  /** keyword 按桩编号、所属场站或所属租户模糊查询 */
  list: (keyword?: string) => http.get<Pile[]>('/piles', { keyword }),
  create: (body: PileInput) => http.post<PileResult>('/piles', body),
  /**
   * 启用/停用充电桩（运营态）。
   * 设备连通状态由心跳自动维护，不能通过本接口设置。
   */
  updateEnabled: (id: number, enabled: boolean) => http.put<Pile>(`/piles/${id}`, { enabled }),
  updateNotify: (id: number, notifyEnabled: boolean) => http.put<Pile>(`/piles/${id}`, { notifyEnabled }),
  downloadQrcode: (gunId: number, filename?: string) =>
    http.download(`/guns/${gunId}/qrcode`, filename || `gun-${gunId}.png`),
}

export const gunsApi = {
  list: (stationId: number) => http.get<Gun[]>('/guns', { stationId }),
}
