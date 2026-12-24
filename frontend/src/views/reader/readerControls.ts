export const readerWidths = {
  narrow: { label: '窄栏', pixels: 660 },
  medium: { label: '适中', pixels: 800 },
  wide: { label: '宽栏', pixels: 960 },
} as const
export type ReaderWidth = keyof typeof readerWidths
export type DayTheme = 'day' | 'paper' | 'green' | 'scroll'
const widthKey = 'yreader.reader.width'
const dayKey = (owner: string) => 'yreader.reader.day_theme:' + owner
function isWidth(value: unknown): value is ReaderWidth {
  return value === 'narrow' || value === 'medium' || value === 'wide'
}
function isDayTheme(value: unknown): value is DayTheme {
  return value === 'day' || value === 'paper' || value === 'green' || value === 'scroll'
}
export function loadReaderWidth(): ReaderWidth {
  try { const v = localStorage.getItem(widthKey); return isWidth(v) ? v : 'medium' } catch { return 'medium' }
}
export function saveReaderWidth(value: ReaderWidth) {
  try { localStorage.setItem(widthKey, value) } catch { /* Keep in-memory preference. */ }
}
export function loadDayTheme(owner: string): DayTheme {
  try { const v = localStorage.getItem(dayKey(owner)); return isDayTheme(v) ? v : 'paper' } catch { return 'paper' }
}
export function saveDayTheme(owner: string, value: DayTheme) {
  try { if (owner) localStorage.setItem(dayKey(owner), value) } catch { /* Keep in-memory preference. */ }
}

export const tapZones = { off: '关闭', vertical: '上下', horizontal: '左右' } as const
export type TapZone = keyof typeof tapZones
export const paragraphGaps = {
  compact: { label: '紧凑', value: '0.5em' },
  normal: { label: '适中', value: '0.9em' },
  relaxed: { label: '宽松', value: '1.4em' },
} as const
export type ParagraphGap = keyof typeof paragraphGaps
const tapZoneKey = 'yreader.reader.tap_zone'
const paragraphGapKey = 'yreader.reader.para_gap'
const paragraphIndentKey = 'yreader.reader.para_indent'
export function loadTapZone(): TapZone {
  try { const v = localStorage.getItem(tapZoneKey); return v === 'vertical' || v === 'horizontal' ? v : 'off' } catch { return 'off' }
}
export function saveTapZone(value: TapZone) {
  try { localStorage.setItem(tapZoneKey, value) } catch { /* Keep in-memory preference. */ }
}
export function loadParagraphGap(): ParagraphGap {
  try { const v = localStorage.getItem(paragraphGapKey); return v === 'compact' || v === 'relaxed' ? v : 'normal' } catch { return 'normal' }
}
export function saveParagraphGap(value: ParagraphGap) {
  try { localStorage.setItem(paragraphGapKey, value) } catch { /* Keep in-memory preference. */ }
}
export function loadParagraphIndent(): boolean {
  try { return localStorage.getItem(paragraphIndentKey) !== 'false' } catch { return true }
}
export function saveParagraphIndent(value: boolean) {
  try { localStorage.setItem(paragraphIndentKey, String(value)) } catch { /* Keep in-memory preference. */ }
}
