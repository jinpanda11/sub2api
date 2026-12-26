import type { ApiKey, Group } from '@/types'

export const INFINITE_CANVAS_KEY_NAME = 'Infinite Canvas'

/**
 * Select and order smart-routing candidate groups for the auto-managed canvas key.
 * Subscription groups returned by /groups/available already have an active
 * subscription, so they are placed first: the backend auth middleware checks
 * the primary group's subscription/balance before smart-route selection.
 */
export function selectSmartRoutingGroupIds(
  groups: Array<Pick<Group, 'id'> & { subscription_type?: Group['subscription_type'] }>
): number[] {
  const seen = new Set<number>()
  const subscriptionIds: number[] = []
  const standardIds: number[] = []
  for (const group of groups) {
    if (!Number.isInteger(group.id) || group.id <= 0 || seen.has(group.id)) continue
    seen.add(group.id)
    if (group.subscription_type === 'subscription') {
      subscriptionIds.push(group.id)
    } else {
      standardIds.push(group.id)
    }
  }
  return [...subscriptionIds, ...standardIds]
}

export function resolveCanvasBaseUrl(rawCanvasUrl: string, pageOrigin: string): string {
  const raw = rawCanvasUrl.trim()
  if (!raw) return ''
  try {
    return new URL(raw, pageOrigin || undefined).href.replace(/\/+$/, '')
  } catch {
    return ''
  }
}

export function resolveCanvasGatewayBaseUrl(canvasBaseUrl: string, pageOrigin: string): string {
  if (!canvasBaseUrl) return ''
  try {
    const base = new URL(canvasBaseUrl)
    if (base.origin === pageOrigin) {
      return String(pageOrigin).replace(/\/+$/, '')
    }
  } catch {
    return canvasBaseUrl
  }
  return canvasBaseUrl
}

export function findReusableCanvasKey(keys: ApiKey[], name = INFINITE_CANVAS_KEY_NAME): ApiKey | undefined {
  const matches = keys.filter((key) => key.name === name)
  return matches.find(isUsableCanvasKey) ?? matches[0]
}

export function isUsableCanvasKey(key: ApiKey): boolean {
  return key.status === 'active'
    && (!key.expires_at || new Date(key.expires_at).getTime() > Date.now())
    && !(key.quota > 0 && key.quota_used >= key.quota)
}

export function canvasKeyGroupIds(key: ApiKey): number[] {
  if (key.route_group_ids?.length) return [...key.route_group_ids]
  if (key.group_id) return [key.group_id]
  return []
}

export type InfiniteCanvasAvailability = 'available' | 'not-installed'

const DEFAULT_CANVAS_PROBE_TIMEOUT_MS = 3000

/**
 * Probe the configured canvas URL before creating an API key or mounting the
 * iframe. A 404 tagged with X-Infinite-Canvas-Status: not-installed means the
 * server has no canvas deployment. Unmarked HEAD 404s are corroborated with a
 * credential-free GET so proxies that reject HEAD still work. Timeouts and
 * network errors fail open to "available".
 */
export async function probeInfiniteCanvasAvailability(
  canvasBaseUrl: string,
  fetchImpl: typeof fetch | undefined = typeof globalThis.fetch === 'function' ? globalThis.fetch : undefined,
  timeoutMs = DEFAULT_CANVAS_PROBE_TIMEOUT_MS
): Promise<InfiniteCanvasAvailability> {
  if (!fetchImpl || !canvasBaseUrl) return 'available'
  const controller = typeof AbortController === 'function' ? new AbortController() : undefined
  const timer = controller && timeoutMs > 0
    ? setTimeout(() => controller.abort(), timeoutMs)
    : undefined
  const reqInit = (method: 'HEAD' | 'GET'): RequestInit => ({
    method,
    credentials: 'same-origin',
    cache: 'no-store',
    ...(controller ? { signal: controller.signal } : {})
  })
  try {
    const probeUrl = canvasBaseUrl.endsWith('/') ? canvasBaseUrl : `${canvasBaseUrl}/`
    const headResponse = await fetchImpl(probeUrl, reqInit('HEAD'))
    if (headResponse.status !== 404) {
      return 'available'
    }
    const statusMarker = headResponse.headers?.get?.('x-infinite-canvas-status')?.toLowerCase()
    if (statusMarker === 'not-installed') {
      return 'not-installed'
    }
    const getResponse = await fetchImpl(probeUrl, reqInit('GET'))
    return getResponse.status === 404 ? 'not-installed' : 'available'
  } catch {
    return 'available'
  } finally {
    if (timer !== undefined) {
      clearTimeout(timer)
    }
  }
}
