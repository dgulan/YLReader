import { describe, expect, it } from 'vitest'
import { validManagedPassword } from './managedPassword'

describe('V2 新设密码', () => {
  it.each([
    ['Abc1234', false], ['Abc12345', true],
    ['abcdefghijkl9', false], ['ABCDEFGHIJKL9', false], ['Abcdefghijkl', false],
    ['Aa1😀界文好é', true], ['Aa1😀界文好', false], ['Éa123456', false],
    ['Aa1! xyZ', true], [`Aa1${'é'.repeat(126)}x`, true],
    [`Aa1${'é'.repeat(127)}`, false], ['Aa1valid\uD800', false],
    ['Aa1valid\0', false], ['Aa1valid\n', false], ['Aa1valid\r', false],
  ])('matches the service rule at boundary %#', (value, valid) => {
    expect(validManagedPassword(value)).toBe(valid)
  })
})
