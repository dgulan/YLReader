import { describe, expect, it } from 'vitest'
import { LINE_HEIGHT_DEFAULT, loadLineHeight, saveLineHeight } from './lineHeight'

function withUnavailableStorage(test: () => void) {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    get() { throw new DOMException('Storage unavailable', 'SecurityError') },
  })
  try { test() }
  finally {
    if (original) Object.defineProperty(globalThis, 'localStorage', original)
    else Reflect.deleteProperty(globalThis, 'localStorage')
  }
}

describe('TestOPT15UnavailableLineHeightStorage', () => {
  it('reader_startup_uses_default', () => withUnavailableStorage(() => {
    expect(() => loadLineHeight(), 'OPT15_LINE_HEIGHT_STORAGE: startup').not.toThrow()
    expect(loadLineHeight()).toBe(LINE_HEIGHT_DEFAULT)
  }))
  it('adjustment_remains_best_effort', () => withUnavailableStorage(() => {
    expect(() => saveLineHeight(2.1), 'OPT15_LINE_HEIGHT_STORAGE: adjustment').not.toThrow()
  }))
  it('explicit_storage_control', () => withUnavailableStorage(() => {
    const values = new Map<string, string>()
    const storage = {
      getItem: (k: string) => values.get(k) ?? null,
      setItem: (k: string, v: string) => { values.set(k, v) },
    }
    saveLineHeight(2.1, storage)
    expect(loadLineHeight(storage)).toBe(2.1)
  }))
  it('operation_errors_remain_nonfatal', () => {
    const storage = {
      getItem: () => { throw new Error('read unavailable') },
      setItem: () => { throw new Error('write unavailable') },
    }
    expect(loadLineHeight(storage)).toBe(LINE_HEIGHT_DEFAULT)
    expect(() => saveLineHeight(2.1, storage)).not.toThrow()
  })
})
