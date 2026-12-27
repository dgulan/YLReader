const readerColors: Record<string, string> = {
  day: '#fbfbf7', paper: '#f6f1e7', night: '#1d2422', green: '#dce8d8', scroll: '#EAE4DA',
}
export function resolveThemeColor(routeName: unknown, readerTheme: string): string {
  if (routeName !== 'reader') return '#fcfbf8'
  return Object.prototype.hasOwnProperty.call(readerColors, readerTheme) ? readerColors[readerTheme]! : '#f6f1e7'
}
export function syncDocumentThemeColor(color: string, doc?: Document): void {
  const target = doc ?? (typeof document === 'undefined' ? undefined : document)
  if (!target) return
  let meta = target.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (!meta) { meta = target.createElement('meta'); meta.name = 'theme-color'; target.head.append(meta) }
  meta.content = color
}
