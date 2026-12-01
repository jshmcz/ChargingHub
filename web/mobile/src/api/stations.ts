import { get, post, put } from './request'
import type {
  Gun,
  Pile,
  PilePayload,
  Station,
  StationPayload,
  StationTariffs,
} from './types'

export const stationApi = {
  /** 用户端 / 管理端共用，返回本租户场站（含枪状态）。keyword 按名称/地址/地区/租户模糊查询 */
  list(keyword?: string): Promise<Station[]> {
    return get<Station[]>('/stations', { keyword })
  },

  guns(stationId: string): Promise<Gun[]> {
    return get<Gun[]>('/guns', { stationId })
  },

  create(payload: StationPayload): Promise<Station> {
    return post<Station>('/stations', payload)
  },

  update(id: string, payload: StationPayload): Promise<Station> {
    return put<Station>(`/stations/${id}`, payload)
  },

  /** 读取场站资费配置（计费模式、默认单价、分时段），用于编辑回填 */
  tariffs(id: string): Promise<StationTariffs> {
    return get<StationTariffs>(`/stations/${id}/tariffs`)
  },

  /** keyword 按桩编号 / 场站 / 租户模糊查询 */
  piles(keyword?: string): Promise<Pile[]> {
    return get<Pile[]>('/piles', { keyword })
  },

  createPile(payload: PilePayload): Promise<Pile> {
    return post<Pile>('/piles', payload)
  },

  updatePile(id: string, status: string): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { status })
  },

  updatePileNotify(id: string, notifyEnabled: boolean): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { notifyEnabled })
  },

  regenerateSecret(id: string): Promise<{ secret: string }> {
    return post<{ secret: string }>(`/piles/${id}/regenerate-secret`)
  },
}
