import { http } from './request'
import type { Reservation } from './types'

export const reservationsApi = {
  /** keyword 按用户姓名或手机号模糊查询（权限范围由服务端控制） */
  list: (keyword?: string) => http.get<Reservation[]>('/reservations', { keyword }),
  cancel: (id: number) => http.post<null>(`/reservations/${id}/cancel`),
  my: () => http.get<Reservation[]>('/my/reservations'),
}
