import 'fake-indexeddb/auto'
import { describe, expect, it } from 'vitest'
import { emptyRule, ruleInput, type RuleDraft } from './replaceRules'

const baseRule = (): RuleDraft => ({
  ...emptyRule(),
  name: '字节上限测试',
  pattern: 'abc',
  replacement: '',
})

describe('CF-0024 replaceRules UTF-8 byte length validation', () => {
  it('accepts ASCII 1023/1024 bytes and rejects 1025 bytes independently', () => {
    expect(ruleInput({ ...baseRule(), pattern: 'a'.repeat(1023), replacement: 'b'.repeat(1023) }).pattern).toHaveLength(1023)
    const atLimit = ruleInput({ ...baseRule(), pattern: 'a'.repeat(1024), replacement: 'b'.repeat(1024) })
    expect(atLimit.pattern).toHaveLength(1024)
    expect(atLimit.replacement).toHaveLength(1024)
    expect(() => ruleInput({ ...baseRule(), pattern: 'a'.repeat(1025), replacement: 'ok' })).toThrow()
    expect(() => ruleInput({ ...baseRule(), pattern: 'ok', replacement: 'b'.repeat(1025) })).toThrow()
  })

  it('counts multibyte UTF-8 bytes rather than characters or UTF-16 code units', () => {
    const cjk1024 = '字'.repeat(341) + 'a' // 341*3 + 1 = 1024 UTF-8 bytes (342 chars)
    const cjk1026 = '字'.repeat(342) // 342*3 = 1026 UTF-8 bytes (342 chars)
    const ext1024 = '𠀀'.repeat(256) // 256*4 = 1024 UTF-8 bytes (256 chars, 512 UTF-16 units)
    const ext1028 = '𠀀'.repeat(257) // 257*4 = 1028 UTF-8 bytes

    expect(ruleInput({ ...baseRule(), pattern: cjk1024, replacement: cjk1024 }).pattern).toBe(cjk1024)
    expect(ruleInput({ ...baseRule(), pattern: ext1024, replacement: ext1024 }).pattern).toBe(ext1024)
    expect(() => ruleInput({ ...baseRule(), pattern: cjk1026, replacement: '' })).toThrow()
    expect(() => ruleInput({ ...baseRule(), pattern: 'ok', replacement: cjk1026 })).toThrow()
    expect(() => ruleInput({ ...baseRule(), pattern: ext1028, replacement: '' })).toThrow()
    expect(() => ruleInput({ ...baseRule(), pattern: 'ok', replacement: ext1028 })).toThrow()
  })

  it('preserves empty pattern rejection and empty replacement allowance without truncation', () => {
    expect(() => ruleInput({ ...baseRule(), pattern: '' })).toThrow()
    expect(ruleInput({ ...baseRule(), pattern: 'valid', replacement: '' }).replacement).toBe('')
  })
})
