import { http } from './request'
import type { Gun, Pile, PileStatus } from './types'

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
  updateStatus: (id: number, status: PileStatus) => http.put<Pile>(`/piles/${id}`, { status }),
  updateNotify: (id: number, notifyEnabled: boolean) => http.put<Pile>(`/piles/${id}`, { notifyEnabled }),
  regenerateSecret: (id: number) => http.post<{ secret: string }>(`/piles/${id}/regenerate-secret`),
  downloadQrcode: (gunId: number, filename?: string) =>
    http.download(`/guns/${gunId}/qrcode`, filename || `gun-${gunId}.png`),
}

export const gunsApi = {
  list: (stationId: number) => http.get<Gun[]>('/guns', { stationId }),
}
