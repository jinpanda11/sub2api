import { channelMonitorUserAPI } from '@/api/channelMonitor'

/**
 * 智能路由编辑器里的分组健康点。
 *
 * 数据来自用户只读的渠道监控接口 `/channel-monitors`：监控项带有
 * `group_name`（分组名在库内唯一）和 `primary_status`。监控功能关闭时
 * 接口返回空列表，此时所有分组显示为 unknown 且不渲染健康点，
 * 不会用假数据误导用户。
 */
export type GroupHealthState = 'healthy' | 'degraded' | 'failed' | 'unknown'

const STATUS_TO_HEALTH: Record<string, GroupHealthState> = {
  operational: 'healthy',
  degraded: 'degraded',
  failed: 'failed',
  error: 'failed'
}

const SEVERITY: Record<GroupHealthState, number> = {
  unknown: 0,
  healthy: 1,
  degraded: 2,
  failed: 3
}

export function normalizeGroupHealthStatus(status?: string | null): GroupHealthState {
  if (!status) return 'unknown'
  return STATUS_TO_HEALTH[status.trim().toLowerCase()] ?? 'unknown'
}

const normalizeName = (name: string | null | undefined) => (name ?? '').trim().toLowerCase()

/** 拉取「分组名 → 健康状态」映射；接口关闭、失败或未登录时返回空对象。 */
export async function fetchGroupHealthByName(): Promise<Record<string, GroupHealthState>> {
  try {
    const response = await channelMonitorUserAPI.list()
    const byName: Record<string, GroupHealthState> = {}
    for (const item of response.items ?? []) {
      const name = normalizeName(item.group_name)
      if (!name) continue
      const state = normalizeGroupHealthStatus(item.primary_status)
      if (state === 'unknown') continue
      const existing = byName[name]
      // 同一分组多个监控项时取最严重的状态
      if (!existing || SEVERITY[state] > SEVERITY[existing]) {
        byName[name] = state
      }
    }
    return byName
  } catch {
    return {}
  }
}

export function groupHealthForName(
  healthByName: Record<string, GroupHealthState>,
  groupName: string
): GroupHealthState {
  return healthByName[normalizeName(groupName)] ?? 'unknown'
}
