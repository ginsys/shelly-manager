import { describe, it, expect, vi, beforeEach } from 'vitest'

// Mock the axios client used by export API
vi.mock('./client', () => {
  return {
    default: {
      get: vi.fn(),
      post: vi.fn(),
      delete: vi.fn(),
    },
  }
})

import api from './client'
import { 
  createBackup, 
  getBackupResult, 
  downloadBackup, 
  listBackups, 
  getBackupStatistics, 
  deleteBackup,
  previewRestore,
  stageRestore,
  getRestoreStatus,
  cancelRestore,
  RESTORE_SQLITE_ONLY,
  buildSMAExportConfig,
  outputPathField,
  type BackupRequest 
} from './export'

describe('backup api', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('builds SMA plugin config without removed or inert options', () => {
    expect(buildSMAExportConfig('/exports', {
      compression_level: 7,
      include_discovered: false,
      exclude_sensitive: true,
    })).toEqual({
      output_path: '/exports',
      compression_level: 7,
      include_discovered: false,
      exclude_sensitive: true,
    })
  })

  it('leaves an empty export output path out of the config', () => {
    const options = { compression_level: 7, include_discovered: false, exclude_sensitive: true }
    expect(buildSMAExportConfig('', options)).not.toHaveProperty('output_path')
    expect(buildSMAExportConfig('  ', options)).not.toHaveProperty('output_path')
    expect(outputPathField('')).toEqual({})
    expect(outputPathField(' sub ')).toEqual({ output_path: 'sub' })
  })

  describe('createBackup', () => {
    it('should create a backup successfully', async () => {
      const mockRequest: BackupRequest = {
        name: 'Test Backup',
        description: 'Test description',
        format: 'json',
        include_settings: true,
        include_schedules: true,
        include_metrics: false
      }

      const mockResponse = {
        data: {
          success: true,
          data: { backup_id: 'backup-123' },
          timestamp: new Date().toISOString()
        }
      }

      ;(api.post as any).mockResolvedValue(mockResponse)

      const result = await createBackup(mockRequest)
      
      expect(result.backup_id).toBe('backup-123')
      expect(api.post).toHaveBeenCalledWith('/export/backup', mockRequest, { timeout: 310_000 })
    })

    it('should handle backup creation errors', async () => {
      const mockRequest: BackupRequest = {
        name: 'Test Backup',
        format: 'json'
      }

      const mockResponse = {
        data: {
          success: false,
          error: { message: 'Backup creation failed' }
        }
      }

      ;(api.post as any).mockResolvedValue(mockResponse)

      await expect(createBackup(mockRequest)).rejects.toThrow('Backup creation failed')
    })
  })

  describe('getBackupResult', () => {
    it('should return backup result', async () => {
      const mockResult = {
        backup_id: 'backup-123',
        name: 'Test Backup',
        format: 'json',
        device_count: 5,
        file_size: 1024,
        encrypted: false,
        checksum: 'abc123'
      }

      const mockResponse = {
        data: {
          success: true,
          data: mockResult,
          timestamp: new Date().toISOString()
        }
      }

      ;(api.get as any).mockResolvedValue(mockResponse)

      const result = await getBackupResult('backup-123')
      
      expect(result).toEqual(mockResult)
      expect(api.get).toHaveBeenCalledWith('/export/backup/backup-123')
    })
  })

  describe('downloadBackup', () => {
    it('should download backup as blob', async () => {
      const mockBlob = new Blob(['test data'], { type: 'application/zip' })
      
      ;(api.get as any).mockResolvedValue({ data: mockBlob })

      const result = await downloadBackup('backup-123')
      
      expect(result).toBe(mockBlob)
      expect(api.get).toHaveBeenCalledWith('/export/backup/backup-123/download', {
        responseType: 'blob'
      })
    })
  })

  describe('listBackups', () => {
    it('should list backups with filters', async () => {
      const mockBackups = [
        {
          id: 1,
          backup_id: 'backup-123',
          name: 'Test Backup',
          format: 'json',
          device_count: 5,
          file_size: 1024,
          encrypted: false,
          success: true,
          created_at: new Date().toISOString()
        }
      ]

      const mockResponse = {
        data: {
          success: true,
          data: { backups: mockBackups },
          meta: { pagination: { page: 1, page_size: 20, total_pages: 1, has_next: false, has_previous: false } },
          timestamp: new Date().toISOString()
        }
      }

      ;(api.get as any).mockResolvedValue(mockResponse)

      const result = await listBackups({ 
        page: 1, 
        pageSize: 20, 
        format: 'json', 
        success: true 
      })
      
      expect(result.items).toEqual(mockBackups)
      expect(result.meta?.pagination?.page).toBe(1)
      expect(api.get).toHaveBeenCalledWith('/export/backups', {
        params: { page: 1, page_size: 20, success: true, format: 'json' }
      })
    })

    it('should handle empty backup list', async () => {
      const mockResponse = {
        data: {
          success: true,
          data: { backups: [] },
          timestamp: new Date().toISOString()
        }
      }

      ;(api.get as any).mockResolvedValue(mockResponse)

      const result = await listBackups()
      
      expect(result.items).toEqual([])
    })
  })

  describe('getBackupStatistics', () => {
    it('should return backup statistics', async () => {
      const mockStats = {
        total: 10,
        success: 8,
        failure: 2,
        total_size: 10485760,
        by_format: { json: 5, sma: 3, yaml: 2 },
        last_backup: new Date().toISOString()
      }

      const mockResponse = {
        data: {
          success: true,
          data: mockStats,
          timestamp: new Date().toISOString()
        }
      }

      ;(api.get as any).mockResolvedValue(mockResponse)

      const result = await getBackupStatistics()
      
      expect(result).toEqual(mockStats)
      expect(api.get).toHaveBeenCalledWith('/export/backup-statistics')
    })
  })

  describe('deleteBackup', () => {
    it('should delete backup successfully', async () => {
      const mockResponse = {
        data: {
          success: true,
          timestamp: new Date().toISOString()
        }
      }

      ;(api.delete as any).mockResolvedValue(mockResponse)

      await deleteBackup('backup-123')
      
      expect(api.delete).toHaveBeenCalledWith('/export/backup/backup-123')
    })

    it('should handle delete errors', async () => {
      const mockResponse = {
        data: {
          success: false,
          error: { message: 'Backup not found' }
        }
      }

      ;(api.delete as any).mockResolvedValue(mockResponse)

      await expect(deleteBackup('backup-123')).rejects.toThrow('Backup not found')
    })
  })

  describe('previewRestore', () => {
    it('posts only the backup id and returns the check result', async () => {
      const mockPreview = {
        backup_id: 'backup-123',
        name: 'nightly',
        valid: true,
        file_size: 4096,
        record_count: 12,
        created_at: '2026-11-20T08:15:00Z',
        warnings: ["Only the file's presence and size were checked; its contents were not read."]
      }

      ;(api.post as any).mockResolvedValue({
        data: { success: true, data: mockPreview, timestamp: new Date().toISOString() }
      })

      const result = await previewRestore('backup-123')

      expect(result).toEqual(mockPreview)
      expect(api.post).toHaveBeenCalledWith('/import/restore-preview', { backup_id: 'backup-123' }, { timeout: 310_000 })
    })

    it('throws the server message when the check is refused', async () => {
      ;(api.post as any).mockResolvedValue({
        data: { success: false, error: { message: 'The backup file is not available' } }
      })

      await expect(previewRestore('backup-123')).rejects.toThrow('The backup file is not available')
    })
  })

  describe('previewRestore refusal', () => {
    it('carries the server message of a refused check', async () => {
      ;(api.post as any).mockRejectedValue({
        response: { status: 404, data: { success: false, error: { message: 'Backup not found' } } },
      })

      await expect(previewRestore('gone')).rejects.toThrow('Backup not found')
    })
  })

  describe('staged restore', () => {
    const refused = (status: number, message: string) => ({
      response: { status, data: { success: false, error: { message } } },
    })

    it('stages by backup id only', async () => {
      ;(api.post as any).mockResolvedValue({
        status: 202,
        data: { success: true, data: { backup_id: 'b1', applies: 'at the next start' } },
      })

      await stageRestore('b1')

      expect(api.post).toHaveBeenCalledWith('/import/restore', { backup_id: 'b1' })
    })

    it('says so when the database is not SQLite', async () => {
      ;(api.post as any).mockRejectedValue(refused(501, 'Restore is available for SQLite databases only'))

      await expect(stageRestore('b1')).rejects.toThrow(RESTORE_SQLITE_ONLY)
    })

    it('carries the reason of a refused backup', async () => {
      ;(api.post as any).mockRejectedValue(refused(422, 'The backup is not a SQLite database'))

      await expect(stageRestore('b1')).rejects.toThrow('The backup is not a SQLite database')
    })

    it('marks a stage call that got no answer, since the server may have staged it', async () => {
      ;(api.post as any).mockRejectedValue(new Error('Network Error'))
      const lost = await stageRestore('b1').catch((e) => e)
      expect(lost.answered).toBe(false)

      ;(api.post as any).mockRejectedValue(refused(422, 'The backup is not a SQLite database'))
      const refusedStage = await stageRestore('b1').catch((e) => e)
      expect(refusedStage.answered).toBe(true)
    })

    it.each([408, 500, 502, 503, 504])(
      'does not take a %i for proof that nothing was staged: the handler may have gone on',
      async (status) => {
        ;(api.post as any).mockRejectedValue(refused(status, 'Request processing timeout'))

        const err = await stageRestore('b1').catch((e) => e)

        expect(err.answered).toBe(false)
      },
    )

    it.each([400, 404, 422, 501])('takes a %i for a refusal that staged nothing', async (status) => {
      ;(api.post as any).mockRejectedValue(refused(status, 'Refused'))

      const err = await stageRestore('b1').catch((e) => e)

      expect(err.answered).toBe(true)
      expect(err.status).toBe(status)
    })

    it('reads the pending restore and the last result', async () => {
      ;(api.get as any).mockResolvedValue({
        data: {
          success: true,
          data: {
            pending: { backup_id: 'b1', staged_at: '2026-11-20T18:00:00Z', sha256: 'x' },
            last_result: { status: 'failed', backup_id: 'b0', at: '2026-11-20T17:00:00Z', error: 'The restore failed' },
            running: true,
          },
        },
      })

      const status = await getRestoreStatus()

      expect(api.get).toHaveBeenCalledWith('/import/restore')
      expect(status.supported).toBe(true)
      expect(status.running).toBe(true)
      expect(status.pending?.backup_id).toBe('b1')
      expect(status.lastResult?.error).toBe('The restore failed')
    })

    it('reads an answer without a pending restore or a result', async () => {
      ;(api.get as any).mockResolvedValue({ data: { success: true, data: {} } })

      expect(await getRestoreStatus()).toEqual({ supported: true, live: false, running: false, pending: null, lastResult: null })
    })

    it('reports a 501 as unsupported, not as an error', async () => {
      ;(api.get as any).mockRejectedValue(refused(501, 'Restore is available for SQLite databases only'))

      expect(await getRestoreStatus()).toEqual({ supported: false, pending: null, lastResult: null })
    })

    it('cancels with DELETE and counts a 404 as cancelled', async () => {
      ;(api.delete as any).mockResolvedValueOnce({ status: 204 })
      await cancelRestore()
      expect(api.delete).toHaveBeenCalledWith('/import/restore')

      ;(api.delete as any).mockRejectedValueOnce(refused(404, 'Pending restore not found'))
      await expect(cancelRestore()).resolves.toBeUndefined()
    })

    it('fails a cancel the server could not do', async () => {
      ;(api.delete as any).mockRejectedValue(refused(500, 'Internal error'))

      await expect(cancelRestore()).rejects.toThrow('Internal error')
    })
  })
})
