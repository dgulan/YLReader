const readerColors: Record<string, string> = {
  day: '#fbfbf7', paper: '#f6f1e7', night: '#1d2422', green: '#dce8d8', scroll: '#EAE4DA',
}
export interface ThemeSurfaceOptions {
  surface?: boolean
  dark?: boolean
}
export function resolveThemeColor(routeName: unknown, readerTheme: string): string {
  if (routeName !== 'reader') return '#fcfbf8'
  return Object.prototype.hasOwnProperty.call(readerColors, readerTheme) ? readerColors[readerTheme]! : '#f6f1e7'
}
export function syncDocumentThemeColor(color: string, doc?: Document, options?: ThemeSurfaceOptions): void {
  const target = doc ?? (typeof document === 'undefined' ? undefined : document)
  if (!target) return
  const existing = [...target.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')]
  if (existing.length !== 1 || existing[0]!.content !== color) {
    // Replace the meta node rather than mutating content in-place so iOS Safari /
    // standalone PWA WebKit reliably re-evaluates light-to-light theme-color updates.
    for (const node of existing) node.remove()
    const meta = target.createElement('meta')
    meta.name = 'theme-color'
    meta.content = color
    target.head.append(meta)
  }
  if (options?.surface === true) {
    target.documentElement.style.backgroundColor = color
    target.documentElement.style.colorScheme = options.dark ? 'dark' : 'light'
    if (target.body) target.body.style.backgroundColor = color
  } else if (options?.surface === false) {
    target.documentElement.style.backgroundColor = ''
    target.documentElement.style.colorScheme = ''
    if (target.body) target.body.style.backgroundColor = ''
  }
}
