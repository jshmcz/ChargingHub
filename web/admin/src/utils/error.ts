/**
 * 把捕获到的异常转成可展示的文案。
 *
 * 早期每个页面各自写一份 `errorText(error)` 函数，
 * 十几处重复代码，且行为不一致（有的直接读 error.message，
 * 有的先判断 instanceof Error，结果未知对象会显示 "[object Object]"）。
 * 这里统一到一处。
 */
export function errorText(error: unknown): string {
  if (error instanceof Error && error.message) return error.message
  if (typeof error === 'string' && error) return error
  return '请求失败'
}
