import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client', () => {
  return {
    default: {
      get: vi.fn(),
      post: vi.fn(),
      put: vi.fn(),
      patch: vi.fn(),
      delete: vi.fn(),
    },
  }
})

import api from '../client'
import { TemplateSaveError } from '../templates'
import {
  getDeviceTemplatesNew,
  setDeviceTemplatesNew,
  addDeviceTemplateNew,
  removeDeviceTemplateNew,
  getDeviceOverridesNew,
  setDeviceOverridesNew,
  patchDeviceOverridesNew,
  deleteDeviceOverridesNew,
  getDesiredConfigNew,
  getConfigStatusNew,
  applyDeviceConfigNew,
  StaleOverridesError,
} from '../configNew'

describe('configNew API', () => {
  beforeEach(() => {
    ;(api.get as any).mockReset()
    ;(api.post as any).mockReset()
    ;(api.put as any).mockReset()
    ;(api.patch as any).mockReset()
    ;(api.delete as any).mockReset()
  })

  it('getDeviceTemplatesNew calls /devices/:id/templates/new', async () => {
    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: {
          templates: [{ id: 1, name: 'Test', scope: 'global', config: {} }],
          template_ids: [1],
        },
      },
    })

    const result = await getDeviceTemplatesNew(123)
    expect(result.template_ids).toEqual([1])
    expect(api.get).toHaveBeenCalledWith('/devices/123/templates/new')
  })

  it('setDeviceTemplatesNew puts template IDs', async () => {
    ;(api.put as any).mockResolvedValue({
      data: {
        success: true,
        data: {
          templates: [],
          template_ids: [1, 2],
        },
      },
    })

    const result = await setDeviceTemplatesNew(123, [1, 2])
    expect(result.template_ids).toEqual([1, 2])
    expect(api.put).toHaveBeenCalledWith('/devices/123/templates/new', { template_ids: [1, 2] })
  })

  it('addDeviceTemplateNew posts to add template', async () => {
    ;(api.post as any).mockResolvedValue({
      data: {
        success: true,
        data: { templates: [] },
      },
    })

    await addDeviceTemplateNew({ deviceId: 123, templateId: 5 })
    expect(api.post).toHaveBeenCalledWith('/devices/123/templates/new/5', null, { params: { position: undefined } })
  })

  it('removeDeviceTemplateNew deletes template from device', async () => {
    ;(api.delete as any).mockResolvedValue({
      data: {
        success: true,
        data: { templates: [] },
      },
    })

    await removeDeviceTemplateNew(123, 5)
    expect(api.delete).toHaveBeenCalledWith('/devices/123/templates/new/5')
  })

  it('getDeviceOverridesNew gets overrides', async () => {
    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: { overrides: { mqtt: { enable: true } } },
      },
    })

    const result = await getDeviceOverridesNew(123)
    expect(result.overrides).toEqual({ mqtt: { enable: true } })
    expect(api.get).toHaveBeenCalledWith('/devices/123/overrides/new')
  })

  it('setDeviceOverridesNew puts overrides', async () => {
    ;(api.put as any).mockResolvedValue({
      data: {
        success: true,
        data: { overrides: { mqtt: { enable: false } } },
      },
    })

    const result = await setDeviceOverridesNew(123, { mqtt: { enable: false } })
    expect(result.overrides).toEqual({ mqtt: { enable: false } })
    expect(api.put).toHaveBeenCalledWith('/devices/123/overrides/new', { mqtt: { enable: false } })
  })

  // The override routes refuse a value outside the schema with 400 and error.details.fields, as the
  // template routes do (ginsys/shelly-manager#522).
  it('a refused override body becomes a TemplateSaveError with the field list, for PUT and PATCH', async () => {
    const fields = [{ path: 'mqtt.port', message: 'Must be at most 65535' }]
    const refused = {
      response: { status: 400, data: { success: false, error: { code: 'VALIDATION_FAILED', message: 'Validation failed', details: { fields } } } },
    }
    ;(api.put as any).mockRejectedValue(refused)
    ;(api.patch as any).mockRejectedValue(refused)
    for (const err of [
      await setDeviceOverridesNew(123, { mqtt: { port: 99999 } }).catch((e) => e),
      await patchDeviceOverridesNew(123, { mqtt: { port: 99999 } }).catch((e) => e),
    ]) {
      expect(err).toBeInstanceOf(TemplateSaveError)
      expect(err.fields).toEqual(fields)
    }
  })

  it('patchDeviceOverridesNew patches overrides', async () => {
    ;(api.patch as any).mockResolvedValue({
      data: {
        success: true,
        data: { overrides: { mqtt: { server: 'mqtt.local' } } },
      },
    })

    const result = await patchDeviceOverridesNew(123, { mqtt: { server: 'mqtt.local' } })
    expect(result).toEqual({ mqtt: { server: 'mqtt.local' } })
    expect(api.patch).toHaveBeenCalledWith('/devices/123/overrides/new', { mqtt: { server: 'mqtt.local' } })
  })

  it('sends revision when provided and turns a stale 409 into StaleOverridesError on PUT, PATCH and DELETE', async () => {
    const conflict = {
      response: {
        status: 409,
        data: {
          success: false,
          error: {
            code: 'CONFLICT',
            message: 'The device settings changed after you read them. Reload them and try again.',
            details: { overrides: { mqtt: { port: 8883 } }, revision: 4 },
          },
        },
      },
    }
    ;(api.put as any).mockRejectedValue(conflict)
    ;(api.patch as any).mockRejectedValue(conflict)
    ;(api.delete as any).mockRejectedValue(conflict)

    const putErr = await setDeviceOverridesNew(123, { mqtt: { port: 1884 } }, 3).catch((e) => e)
    expect(api.put).toHaveBeenCalledWith('/devices/123/overrides/new', { mqtt: { port: 1884 }, revision: 3 })
    const patchErr = await patchDeviceOverridesNew(123, { mqtt: { port: 1884 } }, 3).catch((e) => e)
    expect(api.patch).toHaveBeenCalledWith('/devices/123/overrides/new', { mqtt: { port: 1884 }, revision: 3 })
    const deleteErr = await deleteDeviceOverridesNew(123, 3).catch((e) => e)
    expect(api.delete).toHaveBeenCalledWith('/devices/123/overrides/new', { params: { revision: 3 } })

    for (const err of [putErr, patchErr, deleteErr]) {
      expect(err).toBeInstanceOf(StaleOverridesError)
      expect(err.current).toEqual({ mqtt: { port: 8883 } })
      expect(err.revision).toBe(4)
    }
  })

  it('deleteDeviceOverridesNew expects 204', async () => {
    ;(api.delete as any).mockResolvedValue({ status: 204, data: '' })

    await deleteDeviceOverridesNew(123)
    expect(api.delete).toHaveBeenCalledWith('/devices/123/overrides/new')
  })

  it('getDesiredConfigNew returns config and sources', async () => {
    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: {
          config: { mqtt: { enable: true } },
          sources: { 'mqtt.enable': 'Global MQTT' },
        },
      },
    })

    const result = await getDesiredConfigNew(123)
    expect(result.config).toEqual({ mqtt: { enable: true } })
    expect(result.sources).toEqual({ 'mqtt.enable': 'Global MQTT' })
    expect(api.get).toHaveBeenCalledWith('/devices/123/desired-config')
  })

  it('getConfigStatusNew returns status', async () => {
    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: {
          device_id: 123,
          config_applied: true,
          has_overrides: false,
          template_count: 2,
          pending_changes: false,
        },
      },
    })

    const result = await getConfigStatusNew(123)
    expect(result.config_applied).toBe(true)
    expect(result.template_count).toBe(2)
    expect(api.get).toHaveBeenCalledWith('/devices/123/config/new/status')
  })

  it('applyDeviceConfigNew posts to apply', async () => {
    ;(api.post as any).mockResolvedValue({
      data: {
        success: true,
        data: {
          success: true,
          applied_count: 3,
          failed_count: 0,
          requires_reboot: false,
        },
      },
    })

    const result = await applyDeviceConfigNew(123)
    expect(result.success).toBe(true)
    expect(result.applied_count).toBe(3)
    // A send can restart the device: the page waits past the 120 s the server gets for it.
    expect(api.post).toHaveBeenCalledWith('/devices/123/config/new/apply', null, { timeout: 130_000 })
  })

})
