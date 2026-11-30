/** 常见邮箱服务商的 SMTP 连接参数，用于按发件邮箱域名自动推断。 */
export interface SmtpPreset {
  host: string
  port: number
  encryption: 'none' | 'ssl' | 'starttls'
  /** 帮助文案：如何获取授权码 */
  hint: string
}

const PRESETS: Record<string, SmtpPreset> = {
  'qq.com': {
    host: 'smtp.qq.com',
    port: 465,
    encryption: 'ssl',
    hint: '在 QQ 邮箱「设置 → 账户 → POP3/IMAP/SMTP 服务」开启 SMTP，并用生成的 16 位授权码作为密码。',
  },
  'foxmail.com': {
    host: 'smtp.qq.com',
    port: 465,
    encryption: 'ssl',
    hint: '在 Foxmail 邮箱设置中开启 SMTP 服务，并使用授权码作为密码。',
  },
  '163.com': {
    host: 'smtp.163.com',
    port: 465,
    encryption: 'ssl',
    hint: '在 163 邮箱「设置 → POP3/SMTP/IMAP」开启 SMTP，并新增授权密码作为密码。',
  },
  '126.com': {
    host: 'smtp.126.com',
    port: 465,
    encryption: 'ssl',
    hint: '在 126 邮箱设置中开启 SMTP 服务，并使用授权码作为密码。',
  },
  'gmail.com': {
    host: 'smtp.gmail.com',
    port: 465,
    encryption: 'ssl',
    hint: '在 Google 账号开启两步验证并生成「应用专用密码」，用它作为密码。',
  },
  'outlook.com': {
    host: 'smtp-mail.outlook.com',
    port: 587,
    encryption: 'starttls',
    hint: '使用 Outlook 邮箱账号密码登录，若开启两步验证需生成应用密码。',
  },
  'hotmail.com': {
    host: 'smtp-mail.outlook.com',
    port: 587,
    encryption: 'starttls',
    hint: '使用 Hotmail 邮箱账号密码登录，若开启两步验证需生成应用密码。',
  },
  'live.com': {
    host: 'smtp-mail.outlook.com',
    port: 587,
    encryption: 'starttls',
    hint: '使用邮箱账号密码登录，若开启两步验证需生成应用密码。',
  },
  'exmail.qq.com': {
    host: 'smtp.exmail.qq.com',
    port: 465,
    encryption: 'ssl',
    hint: '腾讯企业邮箱使用账号密码或客户端专用密码作为密码。',
  },
}

/** 根据发件邮箱推断 SMTP 预设；未知域名返回通用 smtp.<域名>:587 starttls。 */
export function inferSmtpPreset(email: string): SmtpPreset {
  const at = email.lastIndexOf('@')
  const domain = (at >= 0 ? email.slice(at + 1) : '').trim().toLowerCase()
  if (PRESETS[domain]) return PRESETS[domain]
  if (domain) {
    return {
      host: 'smtp.' + domain,
      port: 587,
      encryption: 'starttls',
      hint: '未识别的邮箱服务商，已按通用规则推断参数，可在下方高级设置中手动修改。',
    }
  }
  return {
    host: '',
    port: 465,
    encryption: 'ssl',
    hint: '请输入完整的发件邮箱地址，例如 xxx@qq.com。',
  }
}
