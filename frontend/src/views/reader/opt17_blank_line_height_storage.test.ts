import { describe, expect, it } from 'vitest'
import { LINE_HEIGHT_DEFAULT, LINE_HEIGHT_MAX, LINE_HEIGHT_MIN, loadLineHeight } from './lineHeight'
const storage = (raw: string | null): Pick<Storage, 'getItem'> => ({ getItem: () => raw })
describe('TestOPT17BlankLineHeightStorage', () => {
  it('defaults_when_the_stored_value_is_empty', () => {
    expect(loadLineHeight(storage('')), 'OPT17_BLANK_LINE_HEIGHT: empty is not numeric zero').toBe(LINE_HEIGHT_DEFAULT)
  })
  it('defaults_when_the_stored_value_is_only_whitespace', () => {
    expect(loadLineHeight(storage(' \t　 ')), 'OPT17_BLANK_LINE_HEIGHT: whitespace is not numeric zero').toBe(LINE_HEIGHT_DEFAULT)
  })
  it('still_clamps_explicit_numbers_and_accepts_numeric_padding', () => {
    expect(loadLineHeight(storage('0'))).toBe(LINE_HEIGHT_MIN)
    expect(loadLineHeight(storage('8'))).toBe(LINE_HEIGHT_MAX)
    expect(loadLineHeight(storage(' 1.9 '))).toBe(1.9)
    expect(loadLineHeight(storage(null))).toBe(LINE_HEIGHT_DEFAULT)
  })
})
