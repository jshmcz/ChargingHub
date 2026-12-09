/**
 * 口令强度校验 —— 与后端 internal/app/password.go 的规则保持一致。
 *
 * 为什么前端也要校验：后端从「仅在改密/重置时校验」改成「所有创建路径都校验」，
 * 规则同时收紧到「至少 8 位 + 至少两类字符 + 排除常见弱口令」。
 * 若前端不同步，用户要等提交后才看到后端拒绝，且提示文案分散在两个地方。
 *
 * 这里刻意只做**同步的即时反馈**，最终判定权在后端 ——
 * 前端规则可以被绕过，后端才是唯一可信的判定点。
 */

/** 口令最小长度（与后端 minPasswordLength 一致）。 */
export const MIN_PASSWORD_LENGTH = 8

/**
 * 常见弱口令（与后端 weakPasswords 一致，忽略大小写）。
 * 这里只保留运营最可能随手敲的几个，完整列表由后端把关。
 */
const WEAK_PASSWORDS = [
  'admin123',
  'admin1234',
  'password',
  'password1',
  'password123',
  '123456',
  '12345678',
  '123456789',
  '111111',
  '000000',
  'abc123',
  'qwerty',
  'letmein',
  'welcome',
  'root',
  'root123',
  'test',
  'test123',
  'guest',
  'user',
  'user123',
  'charging123',
  'lunatv123',
]

/**
 * 校验口令强度，返回不合规的原因；合规时返回空串。
 */
export function passwordStrengthError(pwd: string): string {
  const p = pwd.trim()
  if (!p) return '请输入密码'
  if (p.length < MIN_PASSWORD_LENGTH) return `密码长度至少 ${MIN_PASSWORD_LENGTH} 位`
  if (WEAK_PASSWORDS.includes(p.toLowerCase())) return '密码过于简单，请更换'
  let hasLetter = false
  let hasDigit = false
  let hasSymbol = false
  for (const c of p) {
    if (c >= '0' && c <= '9') hasDigit = true
    else if (/[a-zA-Z]/.test(c)) hasLetter = true
    else hasSymbol = true
  }
  const classes = [hasLetter, hasDigit, hasSymbol].filter(Boolean).length
  if (classes < 2) return '密码需至少包含字母、数字、符号中的两类'
  return ''
}
