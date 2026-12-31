import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'

import BackupCreateForm from '../backup/BackupCreateForm.vue'

// The SMA archive is gone from the web UI (ginsys/shelly-manager#1218).
const offered = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAll('option').map(option => option.attributes('value'))

describe('without the SMA archive', () => {
  it('offers no SMA export to create', () => {
    const wrapper = mount(BackupCreateForm, {
      props: {
        createName: '', createDesc: '', createCompression: 'none', createOutputDir: '',
        submitting: false, error: '',
      },
    })
    expect(offered(wrapper)).not.toContain('sma')
  })
})
