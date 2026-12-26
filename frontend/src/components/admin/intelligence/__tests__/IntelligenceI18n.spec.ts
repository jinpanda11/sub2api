import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import IntelligenceStatusCard from '../IntelligenceStatusCard.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import { formatIntelligenceTime, resolveIntlLocale } from '@/utils/intelligenceFormat'
import type { IntelligenceStatusItem } from '@/api/admin/intelligence'

function fixture(): IntelligenceStatusItem {
  return {
    target: {
      id: 1,
      group_id: 5,
      group_name: 'Example Group',
      group_platform: 'openai',
      model: 'gpt-6.3-astra',
      enabled: true,
      interval_seconds: 600,
      animation_enabled: true,
      animation_interval_seconds: 3600,
      audit_enabled: true,
      audit_interval_seconds: 86400,
      audit_sections: ['iq'],
      audit_protocol: 'auto',
      audit_timeout_seconds: 360,
      baseline_iq_score: null,
      last_probe_at: '2026-12-26T05:10:00Z',
      last_animation_at: null,
      last_audit_at: null,
    },
    probe: {
      total: 3,
      passed: 2,
      recent_rate: 2 / 3,
      day_total: 10,
      day_passed: 9,
      day_rate: 0.9,
      effective_rate: 2 / 3,
      state: 'stable',
      score: 80,
      avg_first_token_ms: 1000,
      p95_duration_ms: 2000,
      slowest_avg_ms: 2000,
      cache_rate_24h: 0.5,
      cache_requests_24h: 10,
      latest_question: 'Example question',
      runs: [],
    },
    animation: null,
    animation_run: null,
    audit: null,
  }
}

function mountWithLocale(locale: 'zh' | 'en') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, zh } })
  return mount(IntelligenceStatusCard, {
    props: { item: fixture() },
    global: {
      plugins: [i18n],
      stubs: {
        Icon: { template: '<span class="icon" />' },
      },
    },
  })
}

describe('IntelligenceStatusCard locale messages', () => {
  it('renders percentage rates without duplicate percent signs in Chinese', () => {
    const view = mountWithLocale('zh')
    expect(view.text()).not.toContain('%%')
    expect(view.text()).toContain('近 24 小时 90.0%')
    expect(view.text()).toContain('24h 缓存率 50.0%')
  })

  it('renders percentage rates without duplicate percent signs in English', () => {
    const view = mountWithLocale('en')
    expect(view.text()).not.toContain('%%')
    expect(view.text()).toContain('24h 90.0%')
    expect(view.text()).toContain('24h cache rate 50.0%')
  })

  it('keeps every rate placeholder free of a hard-coded percent sign', () => {
    for (const messages of [zh, en]) {
      const card = messages.admin.intelligence.card
      expect(card.dayRate).not.toContain('{rate}%')
      expect(card.cacheIncluded).not.toContain('{rate}%')
    }
  })

  it('maps app locales to Intl locales and uses the browser timezone', () => {
    expect(resolveIntlLocale('zh')).toBe('zh-CN')
    expect(resolveIntlLocale('en')).toBe('en-US')
    expect(resolveIntlLocale(undefined)).toBe('en-US')

    const spy = vi.spyOn(Intl, 'DateTimeFormat')
    try {
      formatIntelligenceTime('2026-12-26T05:10:00Z', 'en')
      const [intlLocale, options] = spy.mock.calls.at(-1) as [string, Intl.DateTimeFormatOptions]
      expect(intlLocale).toBe('en-US')
      expect(options.timeZone).toBeUndefined()
    } finally {
      spy.mockRestore()
    }
  })
})
