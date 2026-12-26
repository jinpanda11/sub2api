import type { ApiKey } from '@/types'

/**
 * 智能路由字段在不同后端版本里的命名不完全一致：
 * - 新版：`route_group_ids` + `route_mode` / `route_group_count`；
 * - 兼容版：只输出 `group_ids`（与 route_group_ids 等价）；
 * - 旧版：只有 `smart_routing_enabled`，主路由由 `group_id` 表示。
 *
 * 这里集中兜底，列表展示与编辑弹窗都从这里读取候选分组顺序。
 */
export interface ApiKeyRouteFields {
  smart_routing_enabled?: boolean
  group_id?: number | null
  route_group_ids?: number[] | null
  group_ids?: number[] | null
  route_mode?: ApiKey['route_mode']
  route_group_count?: number
  is_smart_routing?: boolean
}

/** 返回候选分组 ID（主路由在首位），route_group_ids 缺失时回退 group_ids。 */
export function getKeyRouteGroupIds(key: ApiKeyRouteFields): number[] {
  if (Array.isArray(key.route_group_ids)) return key.route_group_ids
  if (Array.isArray(key.group_ids)) return key.group_ids
  if (key.smart_routing_enabled && key.group_id != null) return [key.group_id]
  return []
}

/** 智能路由候选分组数量（后端有 route_group_count 时优先使用）。 */
export function getKeyRouteGroupCount(key: ApiKeyRouteFields): number {
  if (typeof key.route_group_count === 'number') return key.route_group_count
  return getKeyRouteGroupIds(key).length
}

/** 备用路由数量（候选总数减主路由，最小 0）。 */
export function getKeyBackupRouteCount(key: ApiKeyRouteFields): number {
  return Math.max(0, getKeyRouteGroupCount(key) - 1)
}

/**
 * 是否智能路由 Key。route_mode 是后端权威字段；同时兼容仅有
 * smart_routing_enabled / is_smart_routing 的旧响应。
 */
export function isSmartRoutingKey(key: ApiKeyRouteFields): boolean {
  if (key.route_mode === 'smart') return true
  if (key.route_mode === 'single' || key.route_mode === 'none') {
    // route_mode 明确非智能路由时，仍以 smart_routing_enabled 兜底，
    // 避免旧后端 route_mode 未及时更新导致误改路由。
    return Boolean(key.smart_routing_enabled || key.is_smart_routing)
  }
  if (key.smart_routing_enabled || key.is_smart_routing) return true
  return getKeyRouteGroupIds(key).length > 1
}

/** 路由模式展示文案：智能路由 / 单分组 / 未分组。 */
export function getKeyRouteMode(key: ApiKeyRouteFields): 'none' | 'single' | 'smart' {
  if (key.route_mode) return key.route_mode
  if (isSmartRoutingKey(key)) return 'smart'
  return key.group_id != null || getKeyRouteGroupIds(key).length > 0 ? 'single' : 'none'
}
