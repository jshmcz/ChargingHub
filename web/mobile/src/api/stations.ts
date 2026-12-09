import { get, post, put, request } from './request'
import type {
  Gun,
  Pile,
  PileMaintenanceStatus,
  PilePayload,
  Station,
  StationPayload,
  StationTariffs,
} from './types'

/** 批量导入桩的结果 */
export interface PileImportResult {
  /** 成功创建的桩列表 */
  created: { index: number; deviceNo: string; gunCount: number; gunCodes?: string[] }[]
  /** 失败明细 */
  failed: { index: number; reason: string }[]
}

export const stationApi = {
  /** 用户端 / 管理端共用，返回本租户场站（含枪状态）。keyword 按名称/地址/地区/租户模糊查询 */
  list(keyword?: string): Promise<Station[]> {
    return get<Station[]>('/stations', { keyword })
  },

  guns(stationId: number): Promise<Gun[]> {
    return get<Gun[]>('/guns', { stationId })
  },

  create(payload: StationPayload): Promise<Station> {
    return post<Station>('/stations', payload)
  },

  update(id: number, payload: StationPayload): Promise<Station> {
    return put<Station>(`/stations/${id}`, payload)
  },

  /** 读取场站资费配置（计费模式、默认单价、分时段），用于编辑回填 */
  tariffs(id: number): Promise<StationTariffs> {
    return get<StationTariffs>(`/stations/${id}/tariffs`)
  },

  /** keyword 按桩编号 / 场站 / 租户模糊查询 */
  piles(keyword?: string): Promise<Pile[]> {
    return get<Pile[]>('/piles', { keyword })
  },

  createPile(payload: PilePayload): Promise<Pile> {
    return post<Pile>('/piles', payload)
  },

  /**
   * 启用/停用充电桩（运营态）。
   * 设备连通状态由心跳自动维护，不能通过本接口设置。
   */
  updatePileEnabled(id: number, enabled: boolean): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { enabled })
  },

  updatePileNotify(id: number, notifyEnabled: boolean): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { notifyEnabled })
  },

  /**
   * 标记桩的运维状态（正常 / 故障 / 检修中）。
   *
   * 与「启用」开关不同：启用开关控制是否接单，
   * 运维状态表达的是「这台桩现在不能用」，两者都会阻止新的充电启动。
   */
  updatePileMaintenance(id: number, maintenanceStatus: PileMaintenanceStatus): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { maintenanceStatus })
  },

  /** 登记额定功率（kW），0 表示清除 */
  updatePileRatedPower(id: number, ratedPowerKw: number): Promise<Pile> {
    return put<Pile>(`/piles/${id}`, { ratedPowerKw })
  },

  /**
   * 删除充电桩。
   *
   * 后端会拒绝删除仍有充电订单的桩（历史订单要能追溯到桩编号）。
   */
  removePile(id: number): Promise<boolean> {
    return request<boolean>(`/piles/${id}`, { method: 'DELETE' })
  },

  /**
   * 批量导入充电桩。
   *
   * text 为纯文本：每行一条「桩编号,枪数,额定功率」，
   * 桩编号可留空由平台自动生成。
   * 返回 { created, failed }。
   */
  importPiles(payload: { stationId: number; text: string }): Promise<PileImportResult> {
    return request<PileImportResult>('/piles/import', {
      method: 'POST',
      body: JSON.stringify(payload),
    })
  },
}
