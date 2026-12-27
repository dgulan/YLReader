import { describe, expect, it } from 'vitest'
import { detectHorizontalSwipe, detectTapZoneAction } from './touchNavigation'

describe('detectHorizontalSwipe', () => {
  it('detects clean left/right horizontal chapter swipes', () => {
    expect(detectHorizontalSwipe({ x: 240, y: 300, time: 100 }, { x: 120, y: 308, time: 300 })).toBe('next')
    expect(detectHorizontalSwipe({ x: 100, y: 300, time: 100 }, { x: 220, y: 295, time: 280 })).toBe('prev')
  })

  it('ignores vertical scrolling, slow drags, short taps, and active text selections', () => {
    expect(detectHorizontalSwipe({ x: 200, y: 300, time: 100 }, { x: 150, y: 200, time: 260 })).toBeNull()
    expect(detectHorizontalSwipe({ x: 200, y: 300, time: 100 }, { x: 170, y: 300, time: 200 })).toBeNull()
    expect(detectHorizontalSwipe({ x: 200, y: 300, time: 100 }, { x: 80, y: 300, time: 900 })).toBeNull()
    expect(detectHorizontalSwipe({ x: 240, y: 300, time: 100 }, { x: 120, y: 305, time: 300 }, true)).toBeNull()
  })
})


describe('detectTapZoneAction', () => {
  const rect = { left: 10, top: 20, width: 200, height: 1000 }
  it('keeps the original toggle in off mode and on degenerate or outside geometry', () => {
    expect(detectTapZoneAction('off', { x: 20, y: 30 }, rect)).toBe('toggle-toolbar')
    expect(detectTapZoneAction('vertical', { x: 20, y: 30 }, { ...rect, width: 0 })).toBe('toggle-toolbar')
    expect(detectTapZoneAction('horizontal', { x: 20, y: 30 }, { ...rect, height: 0 })).toBe('toggle-toolbar')
    expect(detectTapZoneAction('vertical', { x: 20, y: 19 }, rect)).toBe('toggle-toolbar')
  })
  it('uses exact 30/40/30 boundaries relative to the viewport', () => {
    for (const [y, action] of [[20, 'prev-page'], [319, 'prev-page'], [320, 'toggle-toolbar'],
      [719, 'toggle-toolbar'], [720, 'next-page'], [1020, 'next-page']] as const) {
      expect(detectTapZoneAction('vertical', { x: 100, y }, rect)).toBe(action)
    }
    for (const [x, action] of [[10, 'prev-page'], [69, 'prev-page'], [70, 'toggle-toolbar'],
      [149, 'toggle-toolbar'], [150, 'next-page'], [210, 'next-page']] as const) {
      expect(detectTapZoneAction('horizontal', { x, y: 500 }, rect)).toBe(action)
    }
  })
})

describe('detectTabSwipe (shelf tab gesture only)', () => {
  it('accepts a light horizontal swipe and a thumb arc without changing reader gestures', async () => {
    const { detectTabSwipe } = await import('./touchNavigation')
    const start = { x: 210, y: 310, time: 100 }
    expect(detectTabSwipe(start, { x: 170, y: 310, time: 900 })).toBe('next')
    expect(detectTabSwipe(start, { x: 293, y: 382, time: 450 })).toBe('prev')
    expect(detectHorizontalSwipe(start, { x: 170, y: 310, time: 500 })).toBeNull()
  })
  it('rejects vertical, slow, tiny, selected and invalid-duration gestures', async () => {
    const { detectTabSwipe } = await import('./touchNavigation')
    const start = { x: 210, y: 310, time: 100 }
    for (const end of [
      { x: 160, y: 370, time: 300 }, { x: 125, y: 383, time: 300 },
      { x: 120, y: 310, time: 901 }, { x: 171, y: 310, time: 300 },
      { x: 100, y: 310, time: 100 },
    ]) expect(detectTabSwipe(start, end)).toBeNull()
    expect(detectTabSwipe(start, { x: 100, y: 310, time: 300 }, true)).toBeNull()
    expect(detectTabSwipe(null, { x: 100, y: 310, time: 300 })).toBeNull()
  })
})
