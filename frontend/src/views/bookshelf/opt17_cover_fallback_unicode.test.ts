import { createApp, h, nextTick, ref, type App } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import BookCover from './BookCover.vue'

let app: App | undefined
let host: HTMLDivElement | undefined
async function cover(initial: string) {
  const title = ref(initial)
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(BookCover, { title: title.value }) })
  app.mount(host)
  await nextTick()
  return { title, text: () => host?.querySelector('.book-cover > span')?.textContent }
}
afterEach(() => { app?.unmount(); host?.remove(); app = undefined; host = undefined })
describe('TestOPT17CoverFallbackUnicode', () => {
  it('does_not_cut_a_supplementary_ideograph_in_half', async () => {
    const { text } = await cover('山海日月星𠀀之旅')
    expect(Array.from(text() ?? '', ch => ch.codePointAt(0)), 'OPT17_COVER_UNICODE: never split a supplementary character in the cover label').toEqual([0x5c71, 0x6d77, 0x65e5, 0x6708, 0x661f, 0x20000])
  })
  it('counts_supplementary_characters_as_one_in_updated_titles', async () => {
    const { text, title } = await cover('短书')
    expect(text()).toBe('短书')
    title.value = '🌙🌧️山林晨光'
    await nextTick()
    expect(text(), 'OPT17_COVER_UNICODE: supplementary characters are one code point').toBe('🌙🌧️山林晨')
  })
  it('preserves_the_existing_six_character_preview_for_regular_titles', async () => {
    const { text } = await cover('甲乙丙丁戊己庚')
    expect(text()).toBe('甲乙丙丁戊己')
  })
})
