import { describe, expect, it } from 'vitest'
import { resolveThemeColor, syncDocumentThemeColor } from './themeColor'
describe('theme color', () => {
  it('maps all five reader themes, paper fallback and nonreader shell', () => {
    expect(['day','paper','night','green','scroll','unknown'].map(t=>resolveThemeColor('reader',t))).toEqual(['#fbfbf7','#f6f1e7','#1d2422','#dce8d8','#EAE4DA','#f6f1e7'])
    expect(resolveThemeColor('bookshelf','night')).toBe('#fcfbf8')
  })
  it('creates then updates exactly one theme-color meta without changing other meta', () => {
    const doc = document.implementation.createHTMLDocument()
    const apple = doc.createElement('meta'); apple.name = 'apple-mobile-web-app-status-bar-style'; apple.content='default'; doc.head.append(apple)
    syncDocumentThemeColor('#1d2422',doc); syncDocumentThemeColor('#fcfbf8',doc)
    expect(doc.querySelectorAll('meta[name="theme-color"]')).toHaveLength(1)
    expect(doc.querySelector<HTMLMetaElement>('meta[name="theme-color"]')?.content).toBe('#fcfbf8')
    expect(apple.content).toBe('default')
  })
})
