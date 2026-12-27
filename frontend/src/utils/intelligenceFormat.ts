const SHORT_DATE_TIME_OPTIONS: Intl.DateTimeFormatOptions = {
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false
}

/**
 * 将应用语言映射为 Intl locale。
 */
export function resolveIntlLocale(locale?: string | null): string {
  return (locale || '').toLowerCase().startsWith('zh') ? 'zh-CN' : 'en-US'
}

/**
 * 按当前界面语言和浏览器本地时区格式化智力状态页面的时间。
 */
export function formatIntelligenceTime(
  value: string | null | undefined,
  locale?: string | null,
  options?: Intl.DateTimeFormatOptions
): string {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(resolveIntlLocale(locale), {
    ...SHORT_DATE_TIME_OPTIONS,
    ...options
  }).format(date)
}

/**
 * 审计 probe 错误的友好提示键：把已知的上游拒绝文案映射到 i18n key，
 * 供详情页在原始错误文本之外补充可读指引（不改动后端存储原文）。
 */
export function probeErrorHintKey(error?: string | null): 'allowlist' | 'modelMapping' | '' {
  const e = error || ''
  if (e.includes('is not available for this group')) return 'allowlist'
  if (e.includes('is not supported by any configured account in this group')) return 'modelMapping'
  return ''
}
