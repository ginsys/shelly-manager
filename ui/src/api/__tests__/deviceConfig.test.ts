import { describe, it, expect, vi, beforeEach } from 'vitest'

// Mock the axios client
vi.mock('../client', () => {
  return {
    default: {
      get: vi.fn(),
      post: vi.fn(),
      put: vi.fn()
    }
  }
})

import api from '../client'
import { DEVICE_CALL_TIMEOUT_MS } from '../deviceCallTimeout'
import {
  updateDeviceConfig,
  getConfigHistory,
  getStoredDeviceConfig,
  getTypedDeviceConfig,
  type DeviceConfig
} from '../deviceConfig'

describe('deviceConfig API', () => {
  beforeEach(() => {
    ;(api.get as any).mockReset()
    ;(api.post as any).mockReset()
    ;(api.put as any).mockReset()
  })

  describe('updateDeviceConfig', () => {
    it('updates stored device configuration', async () => {
      const config: DeviceConfig = {
        wifi: { ssid: 'UpdatedNetwork' }
      }

      ;(api.put as any).mockResolvedValue({
        data: {
          success: true,
          data: config,
          timestamp: new Date().toISOString()
        }
      })

      const result = await updateDeviceConfig(123, config)
      expect(result).toEqual(config)
      expect(api.put).toHaveBeenCalledWith('/devices/123/config', config)
    })

    it('throws error on update failure', async () => {
      ;(api.put as any).mockResolvedValue({
        data: {
          success: false,
          error: { message: 'Invalid configuration' }
        }
      })

      await expect(updateDeviceConfig(123, {})).rejects.toThrow('Invalid configuration')
    })
  })

  describe('getConfigHistory', () => {
    const row = (over: Record<string, unknown> = {}) => ({
      id: 7,
      device_id: 123,
      config_id: 1,
      action: 'manual',
      old_config: { mqtt: { user: 'iot' } },
      new_config: { mqtt: { user: 'iot2' } },
      changes: [{ path: 'mqtt.user', expected: 'iot', actual: 'iot2', type: 'modified' }],
      changed_by: 'user',
      created_at: '2026-11-20T10:00:00Z',
      ...over
    })
    const respond = (data: unknown) =>
      (api.get as any).mockResolvedValue({ data: { success: true, data, timestamp: new Date().toISOString() } })

    it('maps the stored rows to history entries', async () => {
      respond([row(), row({ id: 6, action: 'updated', old_config: null, changes: null, changed_by: 'api' })])

      const result = await getConfigHistory(123)

      expect(api.get).toHaveBeenCalledWith('/devices/123/config/history')
      expect(result).toHaveLength(2)
      expect(result[0]).toEqual({
        id: 7,
        deviceId: 123,
        timestamp: '2026-11-20T10:00:00Z',
        source: 'manual',
        user: 'user',
        config: { mqtt: { user: 'iot2' } },
        oldConfig: { mqtt: { user: 'iot' } },
        changes: [{ path: 'mqtt.user', expected: 'iot', actual: 'iot2', type: 'modified' }]
      })
      expect(result[1].source).toBe('updated')
      expect(result[1].oldConfig).toBeNull()
      expect(result[1].changes).toBeNull()
    })

    it('keeps what a read found changed, under the names of the form', async () => {
      const changed = [{ path: 'led.power_indication', expected: true, actual: false }]
      respond([row({ action: 'import', read: { compared: true, settings: changed } })])

      expect((await getConfigHistory(123))[0].read).toEqual({ compared: true, settings: changed })
    })

    it('returns empty history when none exists', async () => {
      respond([])

      expect(await getConfigHistory(123)).toEqual([])
    })

    it('keeps a configuration the server sent as text, so it is shown and never dropped', async () => {
      respond([row({ new_config: '********' })])

      expect((await getConfigHistory(123))[0].config).toBe('********')
    })

    it.each([
      ['the old wrapped shape', { history: [] }],
      ['an empty object', {}],
      ['null', null]
    ])('rejects %s instead of showing an empty history', async (_label, payload) => {
      respond(payload)

      await expect(getConfigHistory(123)).rejects.toThrow('Unexpected configuration history response')
    })

    it('throws the backend message when the request fails', async () => {
      ;(api.get as any).mockResolvedValue({ data: { success: false, error: { message: 'Forbidden' } } })

      await expect(getConfigHistory(123)).rejects.toThrow('Forbidden')
    })
  })

  describe('getStoredDeviceConfig', () => {
    const stored = {
      id: 3,
      device_id: 123,
      template_id: null,
      config: { mqtt: { user: 'iot', pass: '********' } },
      last_synced: '2026-11-20T09:00:00Z',
      sync_status: 'synced',
      created_at: '2026-11-19T09:00:00Z',
      updated_at: '2026-11-20T09:00:00Z'
    }

    it('returns the stored import', async () => {
      ;(api.get as any).mockResolvedValue({ data: { success: true, data: stored } })

      expect(await getStoredDeviceConfig(123)).toEqual(stored)
      expect(api.get).toHaveBeenCalledWith('/devices/123/config')
    })

    it('answers null for a device that was never imported (404)', async () => {
      ;(api.get as any).mockRejectedValue({
        isAxiosError: true,
        response: { status: 404, data: { success: false, error: { code: 'NOT_FOUND', message: 'not found' } } }
      })

      expect(await getStoredDeviceConfig(123)).toBeNull()
    })

    it('rethrows any other failure, so a broken store is not shown as nothing imported', async () => {
      ;(api.get as any).mockRejectedValue({ isAxiosError: true, response: { status: 500, data: {} } })

      await expect(getStoredDeviceConfig(123)).rejects.toMatchObject({ response: { status: 500 } })
    })

    it('throws the backend message on an unsuccessful answer', async () => {
      ;(api.get as any).mockResolvedValue({ data: { success: false, error: { message: 'Broken' } } })

      await expect(getStoredDeviceConfig(123)).rejects.toThrow('Broken')
    })
  })

  describe('getTypedDeviceConfig', () => {
    it('returns the typed configuration of the stored import', async () => {
      const configuration = { mqtt: { user: 'iot', pass: '********' } }
      ;(api.get as any).mockResolvedValue({ data: { success: true, data: { configuration } } })

      expect(await getTypedDeviceConfig(123)).toEqual(configuration)
      expect(api.get).toHaveBeenCalledWith('/devices/123/config/typed')
    })

    it('does not turn a failure into "nothing stored": the server answers 500 when nothing is stored', async () => {
      ;(api.get as any).mockRejectedValue({ isAxiosError: true, response: { status: 500, data: {} } })

      await expect(getTypedDeviceConfig(123)).rejects.toMatchObject({ response: { status: 500 } })
    })

    it('throws the backend message on an unsuccessful answer', async () => {
      ;(api.get as any).mockResolvedValue({ data: { success: false, error: { message: 'Broken' } } })

      await expect(getTypedDeviceConfig(123)).rejects.toThrow('Broken')
    })
  })
})
