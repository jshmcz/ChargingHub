import { showToast } from 'vant'
import router from '@/router'
import { useAuthStore } from '@/stores/auth'
import { API_BASE } from '@/utils/constants'

/** 后端统一响应包装：{ code, message, data } */
export interface ApiEnvelope<T> {
  code: number
  message: string
  data: T
}

export class ApiError extends Error {
  readonly code: number

  constructor(code: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.code = code
  }
}

export type QueryValue = string | number | boolean | null | undefined

/** 请求选项：在 fetch 的 RequestInit 基础上增加静默模式 */
export interface RequestOptions extends RequestInit {
  /**
   * 静默模式：不弹错误提示。
   * 用于轮询这类高频后台请求 —— 网络抖动一次就弹一次 toast，
   * 用户体验非常糟糕（每 5 秒弹一次「网络连接失败」）。
   */
  silent?: boolean
}

function buildUrl(path: string): string {
  if (/^https?:\/\//i.test(path)) return path
  return `${API_BASE}${path.startsWith('/') ? path : `/${path}`}`
}

function withQuery(path: string, params?: Record<string, QueryValue>): string {
  if (!params) return path
  const search = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value === undefined || value === null || value === '') return
    search.append(key, String(value))
  })
  const query = search.toString()
  return query ? `${path}${path.includes('?') ? '&' : '?'}${query}` : path
}

function handleUnauthorized(): void {
  const auth = useAuthStore()
  auth.clearAuth()
  const current = router.currentRoute.value
  if (current.path !== '/login') {
    void router.push({
      path: '/login',
      query: current.fullPath === '/home' ? {} : { redirect: current.fullPath },
    })
  }
}

/** 原生 fetch 封装：自动携带 Bearer token、统一解包、错误提示、401 跳登录 */
export async function request<T = unknown>(
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  const auth = useAuthStore()
  // silent 不是 fetch 的合法选项，必须从 init 里摘掉，
  // 否则会被当成未知字段塞进 RequestInit。
  const { silent, ...init } = options
  const headers = new Headers(init.headers)
  if (init.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  if (auth.token) {
    headers.set('Authorization', `Bearer ${auth.token}`)
  }

  let response: Response
  try {
    response = await fetch(buildUrl(path), { ...init, headers })
  } catch {
    if (!silent) showToast('网络连接失败，请稍后重试')
    throw new ApiError(-1, '网络连接失败，请稍后重试')
  }

  if (response.status === 401) {
    // 登录接口自身的 401 表示「账号或密码错误」（以及登录歧义），
    // 此时不能按「会话过期」处理 —— 否则会清掉本地登录态并把用户
    // 弹回登录页，还显示一句与真实原因不符的提示。
    // 非登录接口的 401 才是真正的会话过期。
    const isLogin = path.includes('/login')
    if (!isLogin) {
      handleUnauthorized()
      if (!silent) showToast('登录已过期，请重新登录')
      throw new ApiError(401, '登录已过期，请重新登录')
    }
    let message = '账号或密码错误'
    try {
      const body = (await response.json()) as ApiEnvelope<T>
      if (body?.message) message = body.message
    } catch {
      /* 响应体异常时用兜底文案 */
    }
    if (!silent) showToast(message)
    throw new ApiError(401, message)
  }

  let envelope: ApiEnvelope<T>
  try {
    envelope = (await response.json()) as ApiEnvelope<T>
  } catch {
    if (!silent) showToast('服务返回数据异常')
    throw new ApiError(-2, '服务返回数据异常')
  }

  if (envelope.code === 401) {
    handleUnauthorized()
  }
  if (envelope.code !== 0) {
    if (!silent) showToast(envelope.message || '请求失败')
    throw new ApiError(envelope.code, envelope.message || '请求失败')
  }

  return envelope.data
}

export function get<T = unknown>(
  path: string,
  params?: Record<string, QueryValue>,
  options?: RequestOptions,
): Promise<T> {
  return request<T>(withQuery(path, params), { ...options, method: 'GET' })
}

export function post<T = unknown>(path: string, body?: unknown): Promise<T> {
  return request<T>(path, {
    method: 'POST',
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
}

export function put<T = unknown>(path: string, body?: unknown): Promise<T> {
  return request<T>(path, {
    method: 'PUT',
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
}
