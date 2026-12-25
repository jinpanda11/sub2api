import { describe, expect, it, vi } from 'vitest'

const { list } = vi.hoisted(() => ({ list: vi.fn() }))

vi.mock('@/api/channelMonitor', () => ({
  channelMonitorUserAPI: { list },
}))

import {
  fetchGroupHealthByName,
  groupHealthForName,
  normalizeGroupHealthStatus
} from '../groupMonitorHealth'

describe('group monitor health helpers', () => {
  it('normalizes monitor statuses', () => {
    expect(normalizeGroupHealthStatus('operational')).toBe('healthy')
    expect(normalizeGroupHealthStatus(' FAILED ')).toBe('failed')
    expect(normalizeGroupHealthStatus('error')).toBe('failed')
    expect(normalizeGroupHealthStatus('degraded')).toBe('degraded')
    expect(normalizeGroupHealthStatus('')).toBe('unknown')
    expect(normalizeGroupHealthStatus('something-else')).toBe('unknown')
  })

  it('maps monitors to group names and keeps the worst status', async () => {
    list.mockResolvedValueOnce({
      items: [
        { group_name: 'OpenAI group', primary_status: 'operational' },
        { group_name: 'openai GROUP ', primary_status: 'failed' },
        { group_name: 'Anthropic group', primary_status: 'degraded' },
        { group_name: '', primary_status: 'operational' },
        { group_name: 'Unknown status', primary_status: 'mystery' },
      ],
    })
    const map = await fetchGroupHealthByName()
    expect(map).toEqual({ 'openai group': 'failed', 'anthropic group': 'degraded' })
    expect(groupHealthForName(map, 'OpenAI group')).toBe('failed')
    expect(groupHealthForName(map, 'Missing group')).toBe('unknown')
  })

  it('returns an empty map when the monitor feature or request fails', async () => {
    list.mockRejectedValueOnce(new Error('disabled'))
    await expect(fetchGroupHealthByName()).resolves.toEqual({})
    list.mockResolvedValueOnce({ items: undefined })
    await expect(fetchGroupHealthByName()).resolves.toEqual({})
  })
})
