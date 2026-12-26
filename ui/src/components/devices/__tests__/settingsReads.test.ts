import { describe, it, expect, beforeEach } from 'vitest'
import { afterApply, applyStarted, readingShown, settingsReads } from '../settingsReads'

beforeEach(() => {
  settingsReads.value = {}
  afterApply.value = {}
})

describe('the note about an apply', () => {
  it('stays when the first reading shown comes only after the read behind the apply failed', () => {
    // The page had shown no reading yet when the apply started.
    applyStarted('7', undefined)
    afterApply.value['7'].busy = false

    readingShown('7', '2026-11-20T09:00:00Z')
    expect(afterApply.value['7']).toBeDefined()

    readingShown('7', '2026-11-21T09:00:00Z')
    expect(afterApply.value['7']).toBeUndefined()
  })
})
