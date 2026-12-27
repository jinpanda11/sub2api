import { describe, expect, it } from 'vitest'
import { probeErrorHintKey } from '../intelligenceFormat'

describe('probeErrorHintKey', () => {
  it('maps allowlist rejection text', () => {
    expect(
      probeErrorHintKey('HTTP 404: Model "gpt-x" is not available for this group; tried 2 times\nupstream said no')
    ).toBe('allowlist')
  })

  it('maps account model_mapping rejection text', () => {
    expect(
      probeErrorHintKey('Model "gpt-x" is not supported by any configured account in this group')
    ).toBe('modelMapping')
  })

  it('returns empty for unknown or missing errors', () => {
    expect(probeErrorHintKey('')).toBe('')
    expect(probeErrorHintKey(undefined)).toBe('')
    expect(probeErrorHintKey('some unrelated upstream failure')).toBe('')
  })
})
