import { describe, expect, it } from 'vitest'
import readerViewRaw from './ReaderView.vue?raw'
import readerFontPickerRaw from './ReaderFontPicker.vue?raw'
import sourceSwitcherRaw from './SourceSwitcher.vue?raw'
import bookmarksPanelRaw from './BookmarksPanel.vue?raw'
import chapterOverrideRaw from './ChapterOverrideDialog.vue?raw'
import bookshelfViewRaw from '@/views/bookshelf/BookshelfView.vue?raw'
import bookCoverRaw from '@/views/bookshelf/BookCover.vue?raw'

type BuiltinFs = { readFileSync: (path: string, encoding: 'utf8') => string }
type NodeProcessLike = { cwd: () => string; getBuiltinModule?: (name: string) => BuiltinFs | undefined }
const nodeProc = (globalThis as { process?: NodeProcessLike }).process!
const readerOverlaysRaw = nodeProc.getBuiltinModule!('node:fs')!.readFileSync(nodeProc.cwd() + '/src/reader-overlays.css', 'utf8')

describe('ylreader-design-eng Phase 1 (UI-01 ~ UI-10)', () => {
  it('uses GPU-composited scaleX progress bar, @starting-style chrome transitions, and tactile press feedback in ReaderView (UI-01, UI-02, UI-04, UI-06)', () => {
    expect(readerViewRaw).toContain("transform: 'scaleX(' + (scrollPercent / 100) + ')'")
    expect(readerViewRaw).not.toContain('transition: width')
    expect(readerViewRaw).toContain('.reader-chapter-track > span { transition: transform var(--dur-press, 120ms)')
    expect(readerViewRaw).toContain('var(--ease-out-ui')
    expect(readerViewRaw).toContain('.reader-header, .reader-footer {')
    expect(readerViewRaw).toContain('display var(--dur-ui, 160ms) allow-discrete')
    expect(readerViewRaw).toContain('.reader-settings { transform: translateY(16px); opacity: 0; }')
    expect(readerViewRaw).toContain('.reader button:active:not(:disabled) { transform: scale(0.97); }')
  })

  it('keeps touch targets at 44px on narrow screens and landscape touch devices (NEW-29, NEW-33)', () => {
    const touch = '@media (max-width: 650px), (pointer: coarse) {'
    expect(readerViewRaw).toContain(touch + '\n  .reader :is(button, select):not(.reader-settings *) { min-height: 44px; }')
    expect(readerViewRaw.split(touch)[1]).toContain('.reader-settings-head button')
    expect(readerViewRaw.split(touch)[1]).toContain('min-width: 44px;\n    min-height: 44px;')
    expect(readerOverlaysRaw).toContain(touch + '\n  .reader dialog :is(button, input, select) { min-height: 44px; }')
    expect(readerFontPickerRaw).toContain(touch + '\n  .reader-font-options button, .reader-font-options select { min-width: 44px; min-height: 44px; }')
    expect(sourceSwitcherRaw).toContain(touch + '\n  button, .switch-sorts button { min-height: 44px; }')
    expect(bookshelfViewRaw.split(touch)[1]).toMatch(/\.book-menu summary::after \{[^}]*width: 44px; height: 44px; clip-path: none;/)
    expect(chapterOverrideRaw).toContain('.override-meta { font-size: 12px; color: var(--reader-muted); margin: 4px 0 12px; overflow-wrap: anywhere; }')
  })

  it('unifies all 4 native reader dialogs with 16px radius, @starting-style scale(0.96), and reduced-motion guard (UI-03, UI-10)', () => {
    for (const [name, content] of [
      ['ReaderView.vue', readerViewRaw],
      ['SourceSwitcher.vue', sourceSwitcherRaw],
      ['BookmarksPanel.vue', bookmarksPanelRaw],
      ['ChapterOverrideDialog.vue', chapterOverrideRaw],
    ] as const) {
      expect(content, name).toContain('border-radius: 16px')
      expect(content, name).toContain('@starting-style')
      expect(content, name).toContain('scale(0.96)')
      expect(content, name).not.toContain('scale(0)')
      expect(content, name).not.toContain('transition: all')
    }
  })

  it('uses interruptible @starting-style toast, origin-aware card menu, cover fade, and reduced-motion tabs in Bookshelf (UI-05, UI-07, UI-08, UI-09, UI-10)', () => {
    expect(bookshelfViewRaw).not.toContain('shelf-toast-lifetime')
    expect(bookshelfViewRaw).toContain('transform: translate(-50%, 8px) scale(0.98)')
    expect(bookshelfViewRaw).toContain('transform-origin: top right')
    expect(bookshelfViewRaw).toContain('transform-origin: top left')
    expect(bookshelfViewRaw).toContain('book-menu-in 150ms var(--ease-out-ui')
    expect(bookshelfViewRaw).not.toMatch(/\.el-tabs__item\)\s*\{[^}]*transition:[^}]*140ms ease/)
    expect(bookCoverRaw).toContain('transition: opacity var(--dur-ui')
  })
})
