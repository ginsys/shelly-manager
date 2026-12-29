import { describe, it, expect, beforeEach, vi } from 'vitest'
import { afterApply, applyStarted, readingShown, readSettingsOf, settingsReads } from '../settingsReads'
import { readDeviceSettings } from '@/api/deviceConfig'

vi.mock('@/api/deviceConfig', () => ({ readDeviceSettings: vi.fn(() => new Promise(() => {})) }))

beforeEach(() => {
  settingsReads.value.clear()
  afterApply.value.clear()
})

describe('the note about an apply', () => {
  it('keeps one earlier note for a refused apply, never a chain of them', () => {
    for (let i = 0; i < 3; i++) {
      applyStarted(7, null)
      afterApply.value.get(7)!.busy = false
    }

    expect(afterApply.value.get(7)!.before).toBeDefined()
    expect(afterApply.value.get(7)!.before!.before).toBeUndefined()
  })

  it('stays when the first reading shown comes only after the read behind the apply failed', () => {
    // The page had shown no reading yet when the apply started.
    applyStarted('7', undefined)
    afterApply.value.get(7)!.busy = false

    readingShown('7', '2026-11-20T09:00:00Z')
    expect(afterApply.value.get(7)).toBeDefined()

    readingShown('7', '2026-11-21T09:00:00Z')
    expect(afterApply.value.get(7)).toBeUndefined()
  })
})

describe('a read of a device', () => {
  it('is one for its id as a number and as text', () => {
    void readSettingsOf(7)
    void readSettingsOf('7')
    void readSettingsOf('007')

    expect(readDeviceSettings).toHaveBeenCalledTimes(1)
  })
})
