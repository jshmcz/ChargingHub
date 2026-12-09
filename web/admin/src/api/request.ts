import type { ApiResponse } from './types'

/** 与 auth store 共用的 token 存储键 */
export const TOKEN_KEY = 'charginghub_token'

export type QueryValue = string | number | boolean | undefined | null

/** 业务错误：code 为服务端业务码，HTTP 401 时为 401，网络异常时为 -1。 */
export class ApiError extends Error {
  code: number

  constructor(code: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.code = code
  }
}

function getBaseUrl(): string {
  return (import.meta.env.VITE_API_BASE as string | undefined) || '/api'
}

function buildQuery(params?: Record<string, QueryValue>): string {
  if (!params) return ''
  const search = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value === undefined || value === null || value === '') return
    search.append(key, String(value))
  })
  const query = search.toString()
  return query ? `?${query}` : ''
}

/**
 * 会话过期处理：清本地登录态并跳登录页，**带上原路径**。
 *
 * 为什么必须带 redirect：
 * 会话过期往往发生在用户填完一长串表单、点了提交的那一刻。
 * 直接跳 /login 的话，用户重新登录后被扔回首页，
 * 刚才填的内容全部消失 —— 客服每天要接一堆「我填了半天点了提交就没了」。
 * 带上原路径，登录后自动回到那一页继续。
 *
 * 用 sessionStorage 而不是 query：query 会把路径暴露在浏览器历史、
 * 书签与 Referer 头里（路径里可能带订单号等标识），
 * sessionStorage 只在当前标签页有效，登录后读一次即清。
 */
const REDIRECT_KEY = 'charginghub_redirect'

function storeRedirect(path: string): void {
  try {
    // 不记录登录页自身，避免「登录页 → 登录页」的循环。
    if (!path || path.startsWith('/login')) return
    sessionStorage.setItem(REDIRECT_KEY, path)
  } catch {
    // 隐私模式下 sessionStorage 可能不可用，忽略即可（只是少了回跳）。
  }
}

/** 取出并清除待回跳路径。 */
export function consumeRedirect(): string {
  try {
    const v = sessionStorage.getItem(REDIRECT_KEY) || ''
    sessionStorage.removeItem(REDIRECT_KEY)
    return v
  } catch {
    return ''
  }
}

function redirectToLogin(): void {
  const path = window.location.pathname + window.location.search
  storeRedirect(path)
  localStorage.removeItem(TOKEN_KEY)
  window.location.href = '/login'
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const url = `${getBaseUrl()}${path}`
  const headers = new Headers(init.headers)
  const token = localStorage.getItem(TOKEN_KEY)
  if (token) {
    headers.set('Authorization', `Bearer ${token}`)
  }
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }

  let response: Response
  try {
    response = await fetch(url, { ...init, headers })
  } catch {
    throw new ApiError(-1, '网络连接失败，请稍后重试')
  }

  if (response.status === 401) {
    // 登录接口自身的 401 表示「账号或密码错误」（以及登录歧义），
    // 要把后端给的具体原因透出来 —— 统一报「登录已过期」会让用户
    // 明明密码输错却收到一句莫名其妙的提示。
    // 非登录接口的 401 才是真正的会话过期。
    const isLogin = path.includes('/login')
    if (!isLogin) {
      redirectToLogin()
      throw new ApiError(401, '登录已过期，请重新登录')
    }
    let message = '账号或密码错误'
    try {
      const body = (await response.json()) as ApiResponse<unknown>
      if (body?.message) message = body.message
    } catch {
      /* 响应体异常时用兜底文案 */
    }
    throw new ApiError(401, message)
  }

  let payload: ApiResponse<T>
  try {
    payload = (await response.json()) as ApiResponse<T>
  } catch {
    throw new ApiError(response.status, '服务响应格式异常')
  }

  if (!payload || payload.code !== 0) {
    throw new ApiError(payload?.code ?? response.status, payload?.message || '请求失败')
  }
  return payload.data
}

function jsonInit(method: string, body?: unknown): RequestInit {
  const init: RequestInit = { method }
  if (body !== undefined) {
    init.body = JSON.stringify(body)
  }
  return init
}

export const http = {
  get<T>(path: string, params?: Record<string, QueryValue>): Promise<T> {
    return request<T>(`${path}${buildQuery(params)}`, { method: 'GET' })
  },
  post<T>(path: string, body?: unknown): Promise<T> {
    return request<T>(path, jsonInit('POST', body))
  },
  put<T>(path: string, body?: unknown): Promise<T> {
    return request<T>(path, jsonInit('PUT', body))
  },
  delete<T>(path: string): Promise<T> {
    return request<T>(path, { method: 'DELETE' })
  },
  /** 下载二进制文件（如二维码 PNG、CSV 导出），返回 Blob。 */
  async download(path: string, filename: string, params?: Record<string, QueryValue>): Promise<void> {
    const url = `${getBaseUrl()}${path}${buildQuery(params)}`
    const token = localStorage.getItem(TOKEN_KEY)
    const headers = new Headers()
    if (token) headers.set('Authorization', `Bearer ${token}`)
    const response = await fetch(url, { headers })
    if (response.status === 401) {
      redirectToLogin()
      throw new ApiError(401, '登录已过期，请重新登录')
    }
    if (!response.ok) {
      let message = '下载失败'
      try {
        const body = await response.json() as ApiResponse<unknown>
        message = body.message || message
      } catch { /* ignore */ }
      throw new ApiError(response.status, message)
    }
    const blob = await response.blob()
    const objectUrl = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = objectUrl
    a.download = filename
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(objectUrl)
  },
}
