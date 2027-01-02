export interface SheetDragPoint {
  readonly x: number
  readonly y: number
  readonly time: number
}

export interface SheetDragSession {
  readonly pointerId: number
  readonly start: SheetDragPoint
  readonly last: SheetDragPoint
  readonly locked: boolean
  readonly offset: number
  readonly velocity: number
  readonly fromHeader: boolean
}

export type SheetDragMoveResult =
  | { readonly action: 'ignore' }
  | { readonly action: 'cancel' }
  | { readonly action: 'drag'; readonly session: SheetDragSession }

export const SHEET_DRAG_SLOP_PX = 8
export const SHEET_DISMISS_MIN_PX = 56
export const SHEET_DISMISS_MAX_PX = 88
export const SHEET_DISMISS_RATIO = 0.28
export const SHEET_FLICK_MIN_PX = 28
export const SHEET_FLICK_VELOCITY = 0.45 // px / ms
const RECENT_FLICK_WINDOW_MS = 120

export function isInteractiveSheetTarget(target: EventTarget | null): boolean {
  if (!target || typeof target !== 'object' || !('closest' in target) || typeof target.closest !== 'function') {
    return false
  }
  return Boolean(target.closest('button, a, input, select, textarea, label'))
}

export function beginSheetDrag(
  pointerId: number,
  point: SheetDragPoint,
  options: { fromHeader: boolean; scrollTop?: number },
): SheetDragSession | null {
  // Only claim gestures starting on the non-scrollable handle/header strip so
  // vertical drags inside the scroll body belong exclusively to native scroll
  // and never race browser pointercancel arbitration (NEW-34).
  if (!options.fromHeader) return null
  return {
    pointerId,
    start: point,
    last: point,
    locked: false,
    offset: 0,
    velocity: 0,
    fromHeader: true,
  }
}

export function updateSheetDrag(
  session: SheetDragSession,
  pointerId: number,
  point: SheetDragPoint,
  scrollTop = 0,
): SheetDragMoveResult {
  if (session.pointerId !== pointerId) return { action: 'ignore' }
  const dx = point.x - session.start.x
  const dy = point.y - session.start.y
  if (!session.locked) {
    if (!session.fromHeader && scrollTop > 0) return { action: 'cancel' }
    if (Math.hypot(dx, dy) < SHEET_DRAG_SLOP_PX) return { action: 'ignore' }
    // Lock strictly to downward vertical drags; horizontal/upward gestures yield immediately.
    if (dy <= 0 || Math.abs(dx) > dy * 0.8) return { action: 'cancel' }
  }
  const dt = point.time - session.last.time
  const stepVelocity = dt > 0 ? (point.y - session.last.y) / dt : session.velocity
  return {
    action: 'drag',
    session: {
      ...session,
      last: point,
      locked: true,
      offset: Math.max(0, dy),
      velocity: stepVelocity,
    },
  }
}

export function shouldDismissSheet(session: SheetDragSession, end: SheetDragPoint, sheetHeight: number): boolean {
  if (!session.locked) return false
  const offset = Math.max(0, end.y - session.start.y)
  const threshold = Math.max(
    SHEET_DISMISS_MIN_PX,
    Math.min(SHEET_DISMISS_MAX_PX, Math.round((sheetHeight > 0 ? sheetHeight : 320) * SHEET_DISMISS_RATIO)),
  )
  if (offset >= threshold) return true
  if (offset < SHEET_FLICK_MIN_PX) return false
  const totalDt = end.time - session.start.time
  const overallVelocity = totalDt > 0 ? offset / totalDt : 0
  const recentVelocity = end.time - session.last.time <= RECENT_FLICK_WINDOW_MS ? session.velocity : 0
  return Math.max(overallVelocity, recentVelocity) >= SHEET_FLICK_VELOCITY
}
