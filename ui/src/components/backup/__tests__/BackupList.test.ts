import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BackupList from '../BackupList.vue'
import type { BackupItem } from '@/api/export'

const backup: BackupItem = {
  id: 1,
  backup_id: 'b1',
  name: 'Backup One',
  format: 'json',
  device_count: 3,
  encrypted: false,
  success: true,
  created_at: '2026-01-01T00:00:00Z',
}

function mountList(props: Partial<Record<string, unknown>> = {}) {
  return mount(BackupList, {
    props: { backups: [backup], loading: false, error: '', ...props },
  })
}

describe('BackupList passwords', () => {
  it('says No passwords on the file that holds none, and on no other', () => {
    const wrapper = mountList({
      backups: [backup, { ...backup, id: 2, backup_id: 'b2', name: 'Backup Two', without_passwords: true }],
    })
    const rows = wrapper.findAll('tbody tr')

    expect(rows[0].text()).not.toContain('No passwords')
    expect(rows[1].text()).toContain('No passwords')
  })
})

describe('BackupList restore gating (#249/#260)', () => {
  it('fails closed by default: restore button disabled and emits nothing', async () => {
    const wrapper = mountList() // no restoreEnabled -> defaults to disabled
    const btn = wrapper.find('.restore-btn')

    expect(btn.exists()).toBe(true)
    expect(btn.attributes('disabled')).toBeDefined()
    expect(btn.attributes('title')).toBe('Not available')

    await btn.trigger('click')
    expect(wrapper.emitted('restore')).toBeFalsy()
  })

  it('emits restore only when explicitly enabled', async () => {
    const wrapper = mountList({ restoreEnabled: true })
    const btn = wrapper.find('.restore-btn')

    expect(btn.attributes('disabled')).toBeUndefined()
    expect(btn.attributes('title')).toBe('Check this backup, then restore it')
    expect(btn.text()).toContain('Restore')
    await btn.trigger('click')
    expect(wrapper.emitted('restore')).toBeTruthy()
  })
})
