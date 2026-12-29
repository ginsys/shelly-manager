import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client', () => {
  return {
    default: {
      get: vi.fn(),
      post: vi.fn(),
      put: vi.fn(),
      delete: vi.fn(),
    },
  }
})

import api from '../client'
import {
  listTemplates,
  getTemplate,
  createTemplate,
  updateTemplate,
  deleteTemplate,
  StaleTemplateError,
  TemplateSaveError,
  type ConfigTemplate,
} from '../templates'

describe('templates API (new config templates)', () => {
  beforeEach(() => {
    ;(api.get as any).mockReset()
    ;(api.post as any).mockReset()
    ;(api.put as any).mockReset()
    ;(api.delete as any).mockReset()
  })

  it('a schema refusal becomes a TemplateSaveError with the field list', async () => {
    const fields = [{ path: 'power_metering.max_power', message: 'Must be at least 0' }]
    ;(api.put as any).mockRejectedValue({
      response: { status: 400, data: { success: false, error: { code: 'VALIDATION_FAILED', message: 'Validation failed', details: { fields } } } },
    })
    const err = await updateTemplate(1, { config: {} }).catch((e) => e)
    expect(err).toBeInstanceOf(TemplateSaveError)
    expect(err.fields).toEqual(fields)
  })

  it('another refusal keeps the server message', async () => {
    ;(api.post as any).mockRejectedValue({
      message: 'Request failed with status code 400',
      response: { status: 400, data: { success: false, error: { message: 'name is required' } } },
    })
    const err = await createTemplate({ name: '', scope: 'global', config: {} }).catch((e) => e)
    expect(err).not.toBeInstanceOf(TemplateSaveError)
    expect(err.message).toBe('name is required')
  })

  it('listTemplates calls /config/templates/new', async () => {
    const templates: ConfigTemplate[] = [
      {
        id: 1,
        name: 'Global MQTT',
        scope: 'global',
        config: { mqtt: { enable: true } },
        created_at: '2026-01-01T00:00:00Z',
        updated_at: '2026-01-01T00:00:00Z',
      },
    ]

    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: { templates },
        timestamp: new Date().toISOString(),
      },
    })

    const result = await listTemplates()
    expect(result).toEqual(templates)
    expect(api.get).toHaveBeenCalledWith('/config/templates/new', { params: { scope: undefined } })
  })

  it('getTemplate calls /config/templates/new/:id', async () => {
    const template: ConfigTemplate = {
      id: 2,
      name: 'Plug Defaults',
      scope: 'device_type',
      device_type: 'SHPLG-S',
      config: { system: { name: 'Plug' } },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
    }

    ;(api.get as any).mockResolvedValue({
      data: {
        success: true,
        data: { template },
        timestamp: new Date().toISOString(),
      },
    })

    const result = await getTemplate(2)
    expect(result).toEqual(template)
    expect(api.get).toHaveBeenCalledWith('/config/templates/new/2')
  })

  it('createTemplate posts to /config/templates/new', async () => {
    const created: ConfigTemplate = {
      id: 3,
      name: 'Office Settings',
      scope: 'group',
      config: { mqtt: { server: 'mqtt.local' } },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    }

    ;(api.post as any).mockResolvedValue({
      data: {
        success: true,
        data: { template: created },
        timestamp: new Date().toISOString(),
      },
    })

    const result = await createTemplate({
      name: created.name,
      scope: created.scope,
      config: created.config,
    })

    expect(result).toEqual(created)
    expect(api.post).toHaveBeenCalledWith('/config/templates/new', {
      name: created.name,
      scope: created.scope,
      config: created.config,
    })
  })

  it('updateTemplate calls /config/templates/new/:id', async () => {
    const updated: ConfigTemplate = {
      id: 5,
      name: 'Updated',
      scope: 'global',
      config: { cloud: { enable: false } },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
    }

    ;(api.put as any).mockResolvedValue({
      data: {
        success: true,
        data: { template: updated, affected_devices: 7 },
        timestamp: new Date().toISOString(),
      },
    })

    const result = await updateTemplate(5, { name: 'Updated', config: updated.config })
    expect(result.template).toEqual(updated)
    expect(result.affected_devices).toBe(7)
    expect(api.put).toHaveBeenCalledWith('/config/templates/new/5', { name: 'Updated', config: updated.config })
  })

  it('a stale 409 becomes a StaleTemplateError with the current template, while a name conflict stays an Error', async () => {
    const current: ConfigTemplate = {
      id: 5,
      name: 'Saved elsewhere',
      scope: 'global',
      config: {},
      revision: 2,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-02T00:00:00Z',
    }
    ;(api.put as any).mockRejectedValueOnce({
      response: {
        status: 409,
        data: {
          success: false,
          error: {
            code: 'CONFLICT',
            message: 'The template changed after you read it. Reload it and try again.',
            details: { template: current },
          },
        },
      },
    })
    const staleErr = await updateTemplate(5, { name: 'Mine', revision: 1 }).catch((e) => e)
    expect(staleErr).toBeInstanceOf(StaleTemplateError)
    expect(staleErr.current).toEqual(current)
    expect(staleErr.message).toContain('changed after you read it')

    ;(api.put as any).mockRejectedValueOnce({
      response: {
        status: 409,
        data: {
          success: false,
          error: { code: 'CONFLICT', message: 'Template with this name already exists' },
        },
      },
    })
    const nameErr = await updateTemplate(5, { name: 'Taken', revision: 2 }).catch((e) => e)
    expect(nameErr).not.toBeInstanceOf(StaleTemplateError)
    expect(nameErr.message).toBe('Template with this name already exists')
  })

  it('deleteTemplate treats 204 as success', async () => {
    ;(api.delete as any).mockResolvedValue({ status: 204, data: '' })

    await deleteTemplate(123)
    expect(api.delete).toHaveBeenCalledWith('/config/templates/new/123')
  })
})
