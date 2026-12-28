import { describe, it, expect } from 'vitest'

// The built app carries Vue without the template compiler, so a component with a `template` text renders
// nothing there while tests, which compile it, pass (ginsys/shelly-manager#1110). Use a `.vue` file or a
// render function.
const sources = import.meta.glob(['../**/*.{vue,ts}', '!../**/__tests__/**', '!../**/*.test.ts', '!../test/**'], {
  query: '?raw',
  import: 'default',
  eager: true
}) as Record<string, string>

describe('application sources', () => {
  it('are read by this check', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(50)
  })

  it('define no component with a template text', () => {
    const offenders = Object.entries(sources)
      .filter(([, text]) => /\btemplate\s*:\s*['"`]/.test(text))
      .map(([file]) => file)

    expect(offenders).toEqual([])
  })
})
