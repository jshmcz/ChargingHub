import { http } from './request'
import type { Gun, Pile, PileMaintenanceStatus } from './types'

export interface PileInput {
  stationId: number
  gunCount: number
  notifyEnabled?: boolean
  /** 额定功率（kW），0 表示未登记 */
  ratedPowerKw?: number
  /** 运维状态（人工标记）：normal / fault / maintenance */
  maintenanceStatus?: PileMaintenanceStatus
}

export interface PileResult extends Pile {
  gunCodes?: string[]
  qrTokens?: string[]
}

/** 批量导入桩的请求体。 */
export interface PileImportInput {
  /** 缺省场站；items 里可逐条覆盖 */
  stationId: number
  /**
   * 每行一条：桩编号、枪数量、额定功率（kW）。
   * 桩编号可留空由平台自动生成；数字按出现顺序解释为「枪数、额定功率」。
   */
  items: {
    stationId?: number
    gunCount: number
    deviceNo?: string
    ratedPowerKw?: number
    maintenanceStatus?: PileMaintenanceStatus
  }[]
}

export interface PileImportResult {
  created: {
    index: number
    deviceNo: string
    gunCount: number
    gunCodes: string[]
    ratedPowerKw?: number
    maintenanceStatus?: PileMaintenanceStatus
  }[]
  failed: { index: number; reason: string }[]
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
  /**
   * 标记桩的运维状态（正常 / 故障 / 检修中）。
   *
   * 与「启用」开关不同：启用开关控制是否接单，
   * 运维状态表达的是「这台桩现在不能用」，两者都会阻止新的充电启动。
   */
  updateMaintenance: (id: number, maintenanceStatus: PileMaintenanceStatus) =>
    http.put<Pile>(`/piles/${id}`, { maintenanceStatus }),
  /** 登记额定功率（kW），0 表示清除 */
  updateRatedPower: (id: number, ratedPowerKw: number) =>
    http.put<Pile>(`/piles/${id}`, { ratedPowerKw }),
  downloadQrcode: (gunId: number, filename?: string) =>
    http.download(`/guns/${gunId}/qrcode`, filename || `gun-${gunId}.png`),
  /** 删除充电桩。桩下还有枪时会被服务端拒绝。 */
  remove: (id: number) => http.delete<boolean>(`/piles/${id}`),
  /** 批量导入充电桩。 */
  import: (body: PileImportInput) => http.post<PileImportResult>('/piles/import', body),
}

export const gunsApi = {
  list: (stationId: number) => http.get<Gun[]>('/guns', { stationId }),
}
