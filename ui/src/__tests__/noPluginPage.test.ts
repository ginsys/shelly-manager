import { describe, it, expect } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { parse } from 'vue/compiler-sfc'
import { routes } from '@/router/routes'

// The Plugins page is gone and no page calls an export format a plugin (ginsys/shelly-manager#1115).
// This reads the texts and the visible attributes of every template. It cannot see a text that a script
// builds, a literal inside {{ }} or a message of the server.
const sources = import.meta.glob('../**/*.vue', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const visible = ['label', 'placeholder', 'title', 'alt', 'aria-label']

function shownTexts(node: any): string[] {
  const own: string[] = node.type === 2 ? [node.content] : []
  for (const prop of node.props ?? []) {
    if (prop.type === 6 && visible.includes(prop.name) && prop.value) own.push(prop.value.content)
  }
  return own.concat(...(node.children ?? []).map(shownTexts))
}

describe('the Plugins page is gone', () => {
  it('leads the old address to Backup Management', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/plugins')
    expect(router.currentRoute.value.path).toBe('/export/backup')
  })

  it('leaves no page that says "plugin"', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(50)
    const offenders = Object.entries(sources).flatMap(([file, source]) =>
      shownTexts(parse(source).descriptor.template?.ast ?? {})
        .filter(text => /\bplugins?\b/i.test(text))
        .map(text => `${file}: ${text.trim()}`),
    )
    expect(offenders).toEqual([])
  })

  it.each([
    ['components/ExportPreviewForm', ['Export format', 'Select an export format…', 'Variant', 'Select a variant…']],
    ['components/ImportPreviewForm', ['Import format', 'Select an import format…', 'No import format can be previewed in the browser.', 'Errors']],
    ['components/FilterBar', ['Format:']],
    ['components/backup/ContentExportsList', ['Export format', 'Variant']],
    ['pages/ExportHistoryPage', ['Export format', 'Variant']],
    ['pages/ImportHistoryPage', ['Import format', 'Variant']],
    ['pages/ExportDetailPage', ['Export format:', 'Variant:']],
    ['pages/ImportDetailPage', ['Import format:', 'Variant:']],
  ])('keeps the format and its variant apart in %s', (file, words) => {
    const texts = shownTexts(parse(sources[`../${file}.vue`]).descriptor.template?.ast).map(text => text.trim())
    expect(texts).toEqual(expect.arrayContaining(words))
    expect(texts).not.toContain('Format')
  })
})
