import type { TapZone } from './readerControls'

export interface TouchPoint {
  x: number
  y: number
  time: number
}

export type SwipeDirection = 'next' | 'prev' | null

export function detectHorizontalSwipe(
  start: TouchPoint | null,
  end: TouchPoint,
  hasSelection = false,
): SwipeDirection {
  if (!start || hasSelection) return null
  const dt = end.time - start.time
  if (dt <= 0 || dt > 600) return null
  const dx = end.x - start.x
  const dy = end.y - start.y
  if (Math.abs(dx) < 72 || Math.abs(dy) > 36 || Math.abs(dx) < Math.abs(dy) * 2) {
    return null
  }
  return dx < 0 ? 'next' : 'prev'
}

export type TapZoneAction = 'prev-page' | 'next-page' | 'toggle-toolbar'

export function detectTapZoneAction(
  mode: TapZone,
  point: { x: number; y: number },
  rect: { left: number; top: number; width: number; height: number },
): TapZoneAction {
  if (mode === 'off' || rect.width <= 0 || rect.height <= 0) return 'toggle-toolbar'
  const ratio = mode === 'vertical' ? (point.y - rect.top) / rect.height : (point.x - rect.left) / rect.width
  if (!Number.isFinite(ratio) || ratio < 0 || ratio > 1) return 'toggle-toolbar'
  return ratio < 0.3 ? 'prev-page' : ratio >= 0.7 ? 'next-page' : 'toggle-toolbar'
}

// Tab navigation tolerates shorter, slightly curved thumb gestures. Reader
// chapter navigation deliberately retains its stricter independent contract.
export function detectTabSwipe(start: TouchPoint | null, end: TouchPoint, hasSelection = false): SwipeDirection {
  if (!start || hasSelection) return null
  const dt = end.time - start.time
  if (dt <= 0 || dt > 800) return null
  const dx = end.x - start.x
  const dy = end.y - start.y
  if (Math.abs(dx) < 40 || Math.abs(dy) > 72 || Math.abs(dx) < Math.abs(dy) * 1.15) return null
  return dx < 0 ? 'next' : 'prev'
}
