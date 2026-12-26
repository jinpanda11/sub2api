import { describe, expect, it } from 'vitest'
import {
  getKeyBackupRouteCount,
  getKeyRouteGroupCount,
  getKeyRouteGroupIds,
  getKeyRouteMode,
  isSmartRoutingKey
} from '../keyRouteGroups'

describe('key route group helpers', () => {
  it('prefers route_group_ids and falls back to group_ids', () => {
    expect(getKeyRouteGroupIds({ route_group_ids: [1, 2], group_ids: [9] })).toEqual([1, 2])
    expect(getKeyRouteGroupIds({ group_ids: [3, 4] })).toEqual([3, 4])
    expect(getKeyRouteGroupIds({ smart_routing_enabled: true, group_id: 5 })).toEqual([5])
    expect(getKeyRouteGroupIds({ group_id: null })).toEqual([])
  })

  it('counts primary and backup routes with route_group_count priority', () => {
    expect(getKeyRouteGroupCount({ route_group_count: 4, route_group_ids: [1, 2] })).toBe(4)
    expect(getKeyRouteGroupCount({ route_group_ids: [1, 2, 3] })).toBe(3)
    expect(getKeyBackupRouteCount({ route_group_ids: [1, 2, 3] })).toBe(2)
    expect(getKeyBackupRouteCount({ route_group_ids: [1] })).toBe(0)
    expect(getKeyBackupRouteCount({})).toBe(0)
  })

  it('detects smart routing from route_mode or smart flags', () => {
    expect(isSmartRoutingKey({ route_mode: 'smart' })).toBe(true)
    expect(isSmartRoutingKey({ smart_routing_enabled: true })).toBe(true)
    expect(isSmartRoutingKey({ is_smart_routing: true })).toBe(true)
    expect(isSmartRoutingKey({ group_ids: [1, 2] })).toBe(true)
    expect(isSmartRoutingKey({ route_mode: 'single', group_id: 1, route_group_ids: [1] })).toBe(false)
    expect(isSmartRoutingKey({ group_id: 1 })).toBe(false)
  })

  it('derives a display route mode', () => {
    expect(getKeyRouteMode({ route_mode: 'none' })).toBe('none')
    expect(getKeyRouteMode({ route_mode: 'single' })).toBe('single')
    expect(getKeyRouteMode({ route_mode: 'smart' })).toBe('smart')
    expect(getKeyRouteMode({ smart_routing_enabled: true })).toBe('smart')
    expect(getKeyRouteMode({ group_id: 1 })).toBe('single')
    expect(getKeyRouteMode({})).toBe('none')
  })
})
