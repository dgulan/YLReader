import { createApp, h, nextTick, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import VirtualList from './VirtualList.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
const items = [
  { id: 'head', label: '上卷', disabled: true },
  { id: 'first', label: '第一章' },
  { id: 'second', label: '第二章' },
  { id: 'part', label: '下卷', disabled: true },
  { id: 'last', label: '第三章' },
  { id: 'end', label: '附录', disabled: true },
]

async function press(selected: string, key: string) {
  host = document.createElement('div')
  document.body.append(host)
  const pick = vi.fn()
  app = createApp({ render: () => h(VirtualList, { items, selected, onSelect: pick }) })
  app.mount(host)
  await nextTick()
  const current = host.querySelector<HTMLButtonElement>('button[tabindex="0"]')
  expect(current?.textContent).toBe(items.find(row => row.id === selected)?.label)
  current!.focus()
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
  current!.dispatchEvent(event)
  await nextTick()
  await nextTick()
  expect(event.defaultPrevented).toBe(true)
  expect(pick).not.toHaveBeenCalled()
  return document.activeElement?.textContent
}

afterEach(() => { app?.unmount(); host?.remove(); app = undefined; host = undefined })

describe('TestOPT15VirtualListPageNavigation', () => {
  it('pagedown_stops_at_last_readable_item', async () => {
    expect(await press('first', 'PageDown'), 'OPT15_VIRTUAL_PAGE_NAV: disabled last row').toBe('第三章')
  })
  it('pageup_stops_at_first_readable_item', async () => {
    expect(await press('last', 'PageUp'), 'OPT15_VIRTUAL_PAGE_NAV: disabled first row').toBe('第一章')
  })
  it('ordinary_arrow_skips_disabled_row', async () => {
    expect(await press('second', 'ArrowDown')).toBe('第三章')
  })
  it('ordinary_arrow_does_not_wrap', async () => {
    expect(await press('first', 'ArrowUp')).toBe('第一章')
  })
})
