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
