/**
 * 验证并规范化 URL
 * 默认只接受绝对 URL（以 http:// 或 https:// 开头），可按需允许相对路径
 * @param value 用户输入的 URL
 * @returns 规范化后的 URL，如果无效则返回空字符串
 */
type SanitizeOptions = {
  allowRelative?: boolean
  allowDataUrl?: boolean
  forbidSvg?: boolean
}

const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|jpg|gif|webp|avif|bmp|x-icon|vnd\.microsoft\.icon)(?:;[a-z0-9.+-]+=[^;,]+)*(?:;base64)?,/i

const SVG_QUERY_PARAM_KEYS = new Set([
  'format',
  'ext',
  'extension',
  'type',
  'mime',
  'mimetype',
  'content_type',
  'content-type',
  'file',
  'filename',
  'image',
  'img',
  'src',
  'url',
])

export function hasUnsafeControlOrBackslash(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f || code === 0x5c) {
      return true
    }
  }
  return false
}

function decodeURIComponentSafe(value: string, maxPasses = 4): string {
  let current = value
  for (let pass = 0; pass < maxPasses; pass += 1) {
    try {
      const next = decodeURIComponent(current)
      if (next === current) break
      current = next
    } catch {
      break
    }
  }
  return current
}

/**
 * 识别所有 SVG 图片 URL 形态（data:image/svg+xml、.svg/.svgz 路径含多层编码或矩阵参数，
 * 以及 ?format=svg / ?ext=svg / ?type=image/svg+xml 等查询参数变形）。
 */
export function isForbiddenSvgUrl(raw: unknown): boolean {
  if (typeof raw !== 'string') return false
  const lower = raw.trim().toLowerCase()
  if (!lower) return false
  if (lower.startsWith('data:image/svg') || lower.includes('image/svg+xml')) return true
  const decodedRaw = decodeURIComponentSafe(lower)
  if (decodedRaw.startsWith('data:image/svg') || decodedRaw.includes('image/svg+xml')) return true

  try {
    const parsed = new URL(lower, 'https://placeholder.invalid')
    const decodedPath = decodeURIComponentSafe(parsed.pathname).toLowerCase()
    const cleanPath = decodedPath.split('\0')[0]
    if (cleanPath.endsWith('.svg') || cleanPath.endsWith('.svgz')) return true
    if (/\.svgz?(?:$|[/?#;\0])/i.test(decodedPath)) return true

    for (const [key, val] of parsed.searchParams.entries()) {
      const k = key.trim().toLowerCase()
      const v = decodeURIComponentSafe(val).trim().toLowerCase()
      if (v.includes('image/svg')) return true
      if (/\.svgz?(?:$|[/?#;\0])/i.test(v)) return true
      if (SVG_QUERY_PARAM_KEYS.has(k) && (v === 'svg' || v === 'svgz')) return true
    }
    return false
  } catch {
    return /\.svgz?(?:[?#;\0]|$)/i.test(decodedRaw) || /(?:^|[?&])(?:format|ext|type|mime)=svgz?(?:&|$)/i.test(decodedRaw)
  }
}

export function sanitizeUrl(value: string, options: SanitizeOptions = {}): string {
  if (typeof value !== 'string' || hasUnsafeControlOrBackslash(value)) {
    return ''
  }
  const trimmed = value.trim()
  if (!trimmed) {
    return ''
  }

  const blockSvg = Boolean(options.forbidSvg || options.allowDataUrl)

  if (
    options.allowRelative &&
    trimmed.startsWith('/') &&
    !trimmed.startsWith('//') &&
    !trimmed.includes('://')
  ) {
    try {
      if (hasUnsafeControlOrBackslash(decodeURIComponent(trimmed))) {
        return ''
      }
    } catch {
      return ''
    }
    if (blockSvg && isForbiddenSvgUrl(trimmed)) {
      return ''
    }
    return trimmed
  }

  // 允许安全位图 data:image/ URL（严禁 SVG）
  if (options.allowDataUrl && trimmed.toLowerCase().startsWith('data:image/')) {
    if (isForbiddenSvgUrl(trimmed) || !SAFE_RASTER_DATA_URL_RE.test(trimmed)) {
      return ''
    }
    return trimmed
  }

  // 只接受绝对 URL，不使用 base URL 来避免相对路径被解析为当前域名
  // 检查是否以 http:// 或 https:// 开头
  if (!trimmed.match(/^https?:\/\//i)) {
    return ''
  }

  if (blockSvg && isForbiddenSvgUrl(trimmed)) {
    return ''
  }

  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (protocol !== 'http:' && protocol !== 'https:') {
      return ''
    }
    const normalized = parsed.toString()
    if (blockSvg && isForbiddenSvgUrl(normalized)) {
      return ''
    }
    return normalized
  } catch {
    return ''
  }
}
