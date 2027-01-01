import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import RestoreModal from '../RestoreModal.vue'
import type { BackupItem, RestorePreview } from '@/api/export'

const backup: BackupItem = {
  id: 1,
  backup_id: 'b1',
  name: 'Nightly',
  format: 'sqlite',
  device_count: 3,
  encrypted: false,
  success: true,
  created_at: '2026-11-20T08:00:00Z',
}

const WARNING = "Only the file's presence and size were checked; its contents were not read."

function preview(valid: boolean): RestorePreview {
  return {
    backup_id: 'b1',
    name: 'Nightly',
    valid,
    file_size: 4096,
    record_count: 3,
    created_at: '2026-11-20T08:00:00Z',
    warnings: [WARNING],
    errors: valid ? [] : ['The backup file is empty or cannot be opened'],
  }
}

function mountModal(props: Record<string, unknown> = {}) {
  return mount(RestoreModal, {
    props: { show: true, backup, preview: null, loading: false, error: '', ...props },
  })
}

describe('RestoreModal', () => {
  it('offers no Stage restore before the backup is checked', () => {
    const wrapper = mountModal()

    expect(wrapper.find('.stage-button').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('not offered')
  })

  it('offers no Stage restore for a backup that is not usable', () => {
    const wrapper = mountModal({ preview: preview(false) })

    expect(wrapper.find('.stage-button').exists()).toBe(false)
  })

  it('offers Stage restore after a usable check and emits it', async () => {
    const wrapper = mountModal({ preview: preview(true) })

    await wrapper.get('.stage-button').trigger('click')

    expect(wrapper.emitted('stage-restore')).toHaveLength(1)
  })

  it('does not take a usable check for proof that the backup restores', () => {
    const wrapper = mountModal({ preview: preview(true) })

    expect(wrapper.text()).toContain(WARNING)
    expect(wrapper.text()).not.toMatch(/will restore|safe to restore/i)
  })

  it('says a restart applies the restore once it is staged, and offers nothing more', () => {
    const wrapper = mountModal({ preview: preview(true), staged: true })

    expect(wrapper.get('[data-testid="restore-staged"]').text()).toBe(
      'The restore is applied when the server next starts. Restart the server to apply it.',
    )
    expect(wrapper.find('.stage-button').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Check backup')
  })

  it('keeps the check and withholds Stage where the database is not SQLite', () => {
    const wrapper = mountModal({ preview: preview(true), restoreSupported: false })

    expect(wrapper.get('[data-testid="restore-sqlite-only"]').text()).toContain('not available for this database')
    expect(wrapper.find('.stage-button').exists()).toBe(false)
    expect(wrapper.text()).toContain('Check backup')
  })

  it('says a staged restore is replaced', () => {
    const wrapper = mountModal({ preview: preview(true), replacesPending: true })

    expect(wrapper.text()).toContain('This replaces the restore already staged.')
  })

  it('does not say it about the restore the window staged itself', () => {
    const wrapper = mountModal({ preview: preview(true), replacesPending: true, staged: true })

    expect(wrapper.text()).not.toContain('This replaces the restore already staged.')
  })

  it('withholds Stage restore while a check runs', () => {
    const wrapper = mountModal({ preview: preview(true), loading: true })

    expect(wrapper.find('.stage-button').exists()).toBe(false)
  })

  it('disables Stage restore while it runs', () => {
    const wrapper = mountModal({ preview: preview(true), staging: true })

    expect(wrapper.get('.stage-button').attributes('disabled')).toBeDefined()
  })
})

describe('RestoreModal, a backup of another key', () => {
  const other = { ...preview(true), other_key: 'k1a2b3' }
  const field = '[data-testid="old-key"]'
  const withKey = '[data-testid="restore-with-old-key"]'
  const without = '[data-testid="restore-without-passwords"]'
  const DROPPED = 'The passwords of this backup are not restored. Type them again afterwards.'

  it('asks for the old key and offers two ways in place of Stage restore', () => {
    const wrapper = mountModal({ preview: other })

    expect(wrapper.text()).toContain("This backup's passwords are encrypted with another key (k1a2b3).")
    expect(wrapper.get(field).attributes('type')).toBe('password')
    expect(wrapper.get(withKey).text()).toBe('Restore')
    expect(wrapper.get(without).text()).toBe('Restore without the passwords')
    expect(wrapper.find('.stage-button').exists()).toBe(false)
  })

  // A restore that is put back at once keeps the server's own set-up tasks, so none of them fails.
  it.each([
    ['says the set-up tasks fail where the restore is staged', {}, true],
    ['says nothing of set-up tasks where the server puts it back', { live: true }, false],
  ])('%s', (_name, props, said) => {
    const wrapper = mountModal({ preview: other, ...props })

    expect(wrapper.text().includes('set-up tasks fail')).toBe(said)
  })

  it.each([
    ['without the id of another key', { preview: preview(true) }],
    ['for a backup that is not usable', { preview: { ...preview(false), other_key: 'k1a2b3' } }],
    ['while a check runs', { preview: other, loading: true }],
    ['where the database cannot restore', { preview: other, restoreSupported: false }],
    ['once the backup is restored', { preview: other, staged: true }],
  ])('asks for no old key %s', (_name, props) => {
    const wrapper = mountModal(props)

    expect(wrapper.find(field).exists()).toBe(false)
    expect(wrapper.find(without).exists()).toBe(false)
  })

  it('sends the old key that was typed', async () => {
    const wrapper = mountModal({ preview: other })
    expect(wrapper.get(withKey).attributes('disabled')).toBeDefined()

    await wrapper.get(field).setValue('b2xkLWtleQ==')
    await wrapper.get(withKey).trigger('click')

    expect(wrapper.emitted('stage-restore')).toEqual([[{ old_key: 'b2xkLWtleQ==' }]])
  })

  it('sends the choice to restore without the passwords, and no key', async () => {
    const wrapper = mountModal({ preview: other })

    await wrapper.get(field).setValue('b2xkLWtleQ==')
    await wrapper.get(without).trigger('click')

    expect(wrapper.emitted('stage-restore')).toEqual([[{ without_passwords: true }]])
  })

  it('offers neither way while the restore runs', async () => {
    const wrapper = mountModal({ preview: other })
    await wrapper.get(field).setValue('b2xkLWtleQ==')

    await wrapper.setProps({ staging: true })

    expect(wrapper.get(withKey).attributes('disabled')).toBeDefined()
    expect(wrapper.get(without).attributes('disabled')).toBeDefined()
  })

  it('keeps the typed key after a refusal, and forgets it when the window closes', async () => {
    const wrapper = mountModal({ preview: other })
    await wrapper.get(field).setValue('b2xkLWtleQ==')

    await wrapper.setProps({ error: 'The old key is not the key of this backup (k1a2b3).' })
    expect((wrapper.get(field).element as HTMLInputElement).value).toBe('b2xkLWtleQ==')

    await wrapper.setProps({ show: false, backup: null, preview: null, error: '' })
    await wrapper.setProps({ show: true, backup, preview: other })
    expect((wrapper.get(field).element as HTMLInputElement).value).toBe('')
  })

  it('says after a restore without the passwords that they are to be typed again', async () => {
    const wrapper = mountModal({ preview: other })
    await wrapper.get(without).trigger('click')
    expect(wrapper.text()).not.toContain(DROPPED)

    await wrapper.setProps({ staged: true })
    expect(wrapper.text()).toContain(DROPPED)

    await wrapper.setProps({ show: false, backup: null, preview: null, staged: false })
    await wrapper.setProps({ show: true, backup, preview: other, staged: true })
    expect(wrapper.text()).not.toContain(DROPPED)
  })

  it('does not say it after a restore with the old key, also where the other way was refused before', async () => {
    const wrapper = mountModal({ preview: other })
    await wrapper.get(without).trigger('click')
    await wrapper.get(field).setValue('b2xkLWtleQ==')
    await wrapper.get(withKey).trigger('click')

    await wrapper.setProps({ staged: true })

    expect(wrapper.text()).not.toContain(DROPPED)
  })
})
