import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client', () => ({
  default: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn()
  }
}))

import api from '../client'
import {
  getDriftCheck,
  setDriftCheck,
  getDriftCheckRun,
  listDriftCheckRuns,
  getDriftReports,
  getDriftTrends,
  resolveDriftTrend,
  generateDeviceDriftReport,
  computeDailyAggregates,
  type DriftCheck,
  type DriftRun,
  type DriftTrend,
  type DriftReport
} from '../drift'

function ok<T>(data: T) {
  return { data: { success: true, data, meta: { version: 'v1' }, timestamp: '2026-04-13T00:00:00Z' } }
}

function fail(message: string) {
  return { data: { success: false, error: { code: 'ERR', message }, meta: { version: 'v1' }, timestamp: '2026-04-13T00:00:00Z' } }
}

describe('Drift API client', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  const check: DriftCheck = {
    enabled: true, cron_spec: '0 3 * * *', allowed: true,
    last_run: null, next_run: null, time_zone: 'CET, UTC+01:00'
  }
  // axios rejects a 4xx answer before the envelope is read: the server's reason is in the error's response.
  const refused = (status: number, error: Record<string, unknown>) =>
    Object.assign(new Error(`Request failed with status code ${status}`), {
      response: { status, data: { success: false, error, timestamp: 'x' } }
    })

  describe('the scheduled check', () => {
    it('reads it', async () => {
      vi.mocked(api.get).mockResolvedValueOnce(ok(check))
      await expect(getDriftCheck()).resolves.toEqual(check)
      expect(api.get).toHaveBeenCalledWith('/config/drift-check')
    })

    it('puts only what changes and returns the check', async () => {
      vi.mocked(api.put).mockResolvedValueOnce(ok(check))
      await expect(setDriftCheck({ enabled: true })).resolves.toEqual(check)
      expect(api.put).toHaveBeenCalledWith('/config/drift-check', { enabled: true })
    })

    it('throws the details of a 400, not "Validation failed", and the message of a 409', async () => {
      vi.mocked(api.put).mockRejectedValueOnce(
        refused(400, { code: 'VALIDATION_FAILED', message: 'Validation failed', details: 'invalid cron spec' })
      )
      await expect(setDriftCheck({ cron_spec: 'x' })).rejects.toThrow('invalid cron spec')
      vi.mocked(api.put).mockRejectedValueOnce(refused(409, { code: 'CONFLICT', message: 'checks are off here' }))
      await expect(setDriftCheck({ enabled: true })).rejects.toThrow('checks are off here')
    })

    it('rethrows the original error when the answer carries no envelope', async () => {
      const original = Object.assign(new Error('Network Error'), { response: undefined })
      vi.mocked(api.put).mockRejectedValueOnce(original)
      await expect(setDriftCheck({ enabled: false })).rejects.toBe(original)
    })

    // A page left during a save: what is read next shows what the save stored.
    it.each(['stored', 'refused'])('reads the check only after a save in flight is %s', async outcome => {
      let settle!: () => void
      vi.mocked(api.put).mockReturnValueOnce(
        new Promise((resolve, reject) => {
          settle = () => (outcome === 'stored' ? resolve(ok(check)) : reject(new Error('refused')))
        })
      )
      vi.mocked(api.get).mockClear()
      vi.mocked(api.get).mockResolvedValueOnce(ok(check))
      const saved = setDriftCheck({ enabled: true }).catch(() => {})
      const read = getDriftCheck()
      await new Promise(resolve => setTimeout(resolve))
      expect(api.get).not.toHaveBeenCalled()

      settle()
      await expect(read).resolves.toEqual(check)
      await saved
    })

    it('lists the recent checks and reads one', async () => {
      const runs: DriftRun[] = [{ id: 3, schedule_id: 1, status: 'completed', started_at: 'x', created_at: 'x' }]
      vi.mocked(api.get).mockResolvedValueOnce(ok(runs))
      await expect(listDriftCheckRuns(10)).resolves.toEqual(runs)
      expect(api.get).toHaveBeenCalledWith('/config/drift-check/runs', { params: { limit: 10 } })

      vi.mocked(api.get).mockResolvedValueOnce(ok({ ...runs[0], devices: [], unchecked: [], schemas: {} }))
      await expect(getDriftCheckRun(3)).resolves.toMatchObject({ id: 3, devices: [] })
      expect(api.get).toHaveBeenLastCalledWith('/config/drift-check/runs/3')
    })
  })

  describe('getDriftReports', () => {
    it('returns raw array of aggregate reports', async () => {
      const reports: DriftReport[] = [{
        id: 1, report_type: 'device', device_id: 5,
        summary: { total_devices: 1 }, devices: [], recommendations: [],
        generated_at: 'x', created_at: 'x'
      }]
      vi.mocked(api.get).mockResolvedValueOnce(ok(reports))

      const result = await getDriftReports(50, 5, 'device')

      expect(api.get).toHaveBeenCalledWith('/config/drift-reports', {
        params: { limit: 50, device_id: 5, type: 'device' }
      })
      expect(result).toEqual(reports)
    })
  })

  describe('getDriftTrends', () => {
    it('returns raw array of per-path trends', async () => {
      const trends: DriftTrend[] = [{
        id: 1, device_id: 5, path: 'wifi.ssid', category: 'network', severity: 'info',
        first_seen: '2026-04-10T00:00:00Z', last_seen: '2026-04-13T00:00:00Z',
        occurrences: 3, resolved: false, created_at: 'x', updated_at: 'x'
      }]
      vi.mocked(api.get).mockResolvedValueOnce(ok(trends))

      const result = await getDriftTrends(200, false, 5)

      expect(api.get).toHaveBeenCalledWith('/config/drift-trends', {
        params: { limit: 200, resolved: false, device_id: 5 }
      })
      expect(result[0].path).toBe('wifi.ssid')
    })
  })

  describe('resolveDriftTrend', () => {
    it('posts to drift-trends/{id}/resolve with empty body for Content-Type middleware', async () => {
      vi.mocked(api.post).mockResolvedValueOnce(ok({ status: 'resolved' }))
      await resolveDriftTrend(42)
      expect(api.post).toHaveBeenCalledWith('/config/drift-trends/42/resolve', {})
    })

    it('throws on failure', async () => {
      vi.mocked(api.post).mockResolvedValueOnce(fail('not found'))
      await expect(resolveDriftTrend(99)).rejects.toThrow('not found')
    })
  })

  describe('generateDeviceDriftReport', () => {
    it('posts and returns single aggregate report', async () => {
      const report: DriftReport = {
        id: 10, report_type: 'device', device_id: 5,
        summary: {}, devices: [], recommendations: [],
        generated_at: 'x', created_at: 'x'
      }
      vi.mocked(api.post).mockResolvedValueOnce(ok(report))

      const result = await generateDeviceDriftReport(5)

      expect(api.post).toHaveBeenCalledWith('/devices/5/drift-report', {})
      expect(result.id).toBe(10)
    })
  })

  describe('computeDailyAggregates', () => {
    const now = new Date('2026-04-13T12:00:00Z')
    beforeEach(() => vi.setSystemTime(now))

    it('buckets by last_seen date and counts resolved/unresolved', () => {
      const trends: DriftTrend[] = [
        { id: 1, device_id: 1, path: 'a', category: 'x', severity: 'low',
          first_seen: '2026-04-12T00:00:00Z', last_seen: '2026-04-12T09:00:00Z',
          occurrences: 1, resolved: false, created_at: 'x', updated_at: 'x' },
        { id: 2, device_id: 2, path: 'b', category: 'x', severity: 'high',
          first_seen: '2026-04-12T00:00:00Z', last_seen: '2026-04-12T10:00:00Z',
          occurrences: 2, resolved: true, resolved_at: '2026-04-12T11:00:00Z',
          created_at: 'x', updated_at: 'x' },
        { id: 3, device_id: 1, path: 'c', category: 'x', severity: 'medium',
          first_seen: '2026-04-13T00:00:00Z', last_seen: '2026-04-13T11:00:00Z',
          occurrences: 5, resolved: false, created_at: 'x', updated_at: 'x' }
      ]

      const result = computeDailyAggregates(trends, 7)

      expect(result).toHaveLength(2)
      expect(result[0]).toEqual({
        date: '2026-04-12',
        totalDrifts: 2,
        resolvedDrifts: 1,
        unresolvedDrifts: 1,
        deviceCount: 2
      })
      expect(result[1]).toEqual({
        date: '2026-04-13',
        totalDrifts: 1,
        resolvedDrifts: 0,
        unresolvedDrifts: 1,
        deviceCount: 1
      })
    })

    it('drops trends outside the cutoff window', () => {
      const trends: DriftTrend[] = [
        { id: 1, device_id: 1, path: 'old', category: 'x', severity: 'low',
          first_seen: '2026-01-01T00:00:00Z', last_seen: '2026-01-01T00:00:00Z',
          occurrences: 1, resolved: false, created_at: 'x', updated_at: 'x' },
        { id: 2, device_id: 1, path: 'new', category: 'x', severity: 'low',
          first_seen: '2026-04-13T00:00:00Z', last_seen: '2026-04-13T00:00:00Z',
          occurrences: 1, resolved: false, created_at: 'x', updated_at: 'x' }
      ]
      const result = computeDailyAggregates(trends, 7)
      expect(result.map(r => r.date)).toEqual(['2026-04-13'])
    })

    it('returns empty array when trends list is empty', () => {
      expect(computeDailyAggregates([], 30)).toEqual([])
    })
  })
})
