import type { AxiosResponse } from 'axios'
import api from './client'
import { errorEnvelopeDetails, errorEnvelopeMessage } from './errorBody'
import type { APIResponse, Metadata } from './types'

// Backup-specific interfaces and methods

export interface BackupRequest {
  name: string
  description?: string
  devices?: number[] // Selected device IDs, empty/null for all
  format?: string // 'sqlite', the only backup format; used when left out
  include_settings?: boolean
  include_schedules?: boolean
  include_metrics?: boolean
  include_passwords?: boolean // on when left out
}

export interface BackupItem {
  id: number
  backup_id: string
  name: string
  description?: string
  format: string
  device_count: number
  file_size?: number
  checksum?: string
  success: boolean
  error_message?: string
  created_at: string
  created_by?: string
  // The file holds no password, key or token.
  without_passwords?: boolean
}

export interface ListBackupsParams {
  page?: number
  pageSize?: number
}

export interface ListBackupsResult {
  items: BackupItem[]
  meta?: Metadata
}

// The server gives a backup, its check and a restore five minutes: a database other than SQLite is copied
// first, and staging a restore can rewrite the passwords of the backup.
const BACKUP_TIMEOUT = 5 * 60 * 1000 + 10_000

export async function createBackup(req: BackupRequest): Promise<{ backup_id: string }> {
  const res = await api.post<APIResponse<{ backup_id: string }>>('/export/backup', req, { timeout: BACKUP_TIMEOUT })
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to create backup')
  }
  return res.data.data
}

// The most the server takes as an uploaded backup file.
export const UPLOAD_LIMIT_MB = 32

// uploadBackup sends a backup file from this computer and returns the name it has in the list. The
// server adds it to the list and restores nothing. byCommand: the server restores into a file, so a
// file that is too large for the page can still be put back on the server itself.
export async function uploadBackup(file: File, byCommand: boolean): Promise<string> {
  if (file.size > UPLOAD_LIMIT_MB * 1024 * 1024) {
    const command = ' To put it back, stop the server and run this on the server itself: shelly-manager restore <file>'
    throw new Error(
      `This file is larger than ${UPLOAD_LIMIT_MB} MiB, the most the page takes. Nothing was added.${byCommand ? command : ''}`,
    )
  }
  const form = new FormData()
  form.append('file', file)
  try {
    const res = await api.post<APIResponse<{ name: string }>>('/import/backup-file', form, { timeout: BACKUP_TIMEOUT })
    return res.data.data!.name
  } catch (e: any) {
    // Without an answer of the server it is not known whether the file was added.
    const status: number | undefined = e?.response?.status
    if (status === 413) {
      throw new Error((await errorEnvelopeMessage(e.response.data)) || 'The file is too large for a proxy in front of the server. Nothing was added.')
    }
    const said = status === 408 ? undefined : await errorEnvelopeMessage(e?.response?.data)
    throw new Error(said || 'No answer from the server. Reload the page: the file is in the list if it arrived.')
  }
}

export async function downloadBackup(id: string): Promise<Blob> {
  const res = await api.get(`/export/backup/${id}/download`, {
    responseType: 'blob'
  })
  return res.data
}

// A download with the file name the server sends. A blob request delivers the server's error envelope
// as a Blob, so a failure shows the envelope's text and not the status text: its details when they are a
// text (a validation refusal says why there, and its message only says it failed), else its message.
// The caller makes the request, so each route stays a literal the route contract test can read.
export async function downloadBlobWithName(
  request: () => Promise<AxiosResponse>,
): Promise<{ blob: Blob; filename?: string }> {
  let res
  try {
    res = await request()
  } catch (e: any) {
    const message = (await errorEnvelopeDetails(e?.response?.data)) ?? (await errorEnvelopeMessage(e?.response?.data))
    if (message) throw new Error(message)
    throw e
  }
  const cd = (res.headers?.['content-disposition'] || res.headers?.['Content-Disposition']) as string | undefined
  let filename: string | undefined
  if (cd) {
    const match = cd.match(/filename\*=UTF-8''([^;]+)|filename="?([^";]+)"?/i)
    filename = decodeURIComponent((match?.[1] || match?.[2] || '').trim()) || undefined
  }
  return { blob: res.data, filename }
}

export function downloadBackupWithName(id: string): Promise<{ blob: Blob; filename?: string }> {
  // Such a file can be 32 MiB, which the client's ten seconds do not cover on a slow line.
  return downloadBlobWithName(() => api.get(`/export/backup/${id}/download`, { responseType: 'blob', timeout: BACKUP_TIMEOUT }))
}

export async function listBackups(params: ListBackupsParams = {}): Promise<ListBackupsResult> {
  const { page = 1, pageSize = 20 } = params
  const res = await api.get<APIResponse<{ backups: BackupItem[] }>>('/export/backups', {
    params: { page, page_size: pageSize },
  })
  if (!res.data.success) {
    throw new Error(res.data.error?.message || 'Failed to load backups')
  }
  return { items: res.data.data?.backups || [], meta: res.data.meta }
}

export async function deleteBackup(id: string): Promise<void> {
  const res = await api.delete(`/export/backup/${id}`)
  // Accept 204 No Content or any 2xx
  if (res.status === 204) return
  const data = res.data as APIResponse<void> | undefined
  if (data && data.success === false) {
    throw new Error(data.error?.message || 'Failed to delete backup')
  }
  // If no body, assume success on 2xx
  if (res.status < 200 || res.status >= 300) {
    throw new Error('Failed to delete backup')
  }
}

// Restore interfaces and methods

// On SQLite a backup is restored in two steps: the server stages a checked copy, and applies it when
// it next starts. On PostgreSQL and MySQL the server puts it back at once (putBack).

export const RESTORE_SQLITE_ONLY = 'Restore is not available for this database'

export interface RestorePending {
  backup_id: string
  staged_at: string
  sha256: string
}

export interface RestoreResult {
  status: 'applied' | 'failed' | 'unknown'
  backup_id?: string
  at: string
  error?: string
  kept_as?: string
}

export interface RestoreStatus {
  supported: boolean
  live?: boolean
  // A put back is under way, started here or in another window.
  running?: boolean
  pending: RestorePending | null
  lastResult: RestoreResult | null
}

export interface RestorePreview {
  backup_id: string
  name: string
  valid: boolean
  file_size: number
  record_count: number
  created_at: string
  errors?: string[]
  warnings?: string[]
  // What the file holds against what is there now; only where it is put back at once.
  content?: { devices: number; templates: number; devices_only_here: number; devices_only_in_file: number }
  // For a file without passwords: what is not saved here either, one line each.
  need_password?: string[]
  // The id of the key the file's passwords are encrypted with, where that is not the server's key.
  other_key?: string
}

// What a restore of a backup of another key needs: that key, or the word that its passwords are dropped.
export type RestoreChoice = { old_key: string } | { without_passwords: true }

export async function previewRestore(backupId: string): Promise<RestorePreview> {
  let res
  try {
    res = await api.post<APIResponse<RestorePreview>>(
      '/import/restore-preview',
      { backup_id: backupId },
      { timeout: BACKUP_TIMEOUT },
    )
  } catch (e: any) {
    throw new Error((await errorEnvelopeMessage(e?.response?.data)) || e?.message || 'Failed to check the backup')
  }
  if (!res.data.success || !res.data.data) {
    throw new Error(res.data.error?.message || 'Failed to check the backup')
  }
  return res.data.data
}

// The server's reason for a refused restore call: the SQLite-only sentence for a 501, else the
// message of its error envelope. The error carries the HTTP status (undefined without a response).
async function restoreFailure(e: any, fallback: string): Promise<Error & { status?: number }> {
  const status: number | undefined = e?.response?.status
  if (status === 501) return Object.assign(new Error(RESTORE_SQLITE_ONLY), { status })
  return Object.assign(new Error((await errorEnvelopeMessage(e?.response?.data)) || e?.message || fallback), { status })
}

// Answers with what will need a password after the restore.
export async function stageRestore(backupId: string, choice?: RestoreChoice): Promise<string[]> {
  try {
    const res = await api.post<APIResponse<{ applies?: string; need_password?: string[] }>>(
      '/import/restore',
      { backup_id: backupId, ...choice },
      { timeout: BACKUP_TIMEOUT },
    )
    // A proxy's page with status 200 does not say that the restore is staged.
    if (res.data?.data?.applies !== 'at the next start') throw new Error('The answer was not from Shelly Manager.')
    return res.data.data.need_password ?? []
  } catch (e: any) {
    const err = await restoreFailure(e, 'Failed to stage the restore')
    // `answered` is true only for a refusal that staged nothing (4xx, or the 501 of a database that
    // is not SQLite). No response, a 408 or another 5xx leaves the outcome unknown: the server's
    // timeout answer can be written while the handler goes on to stage the restore.
    const refused = err.status !== undefined && (err.status < 500 || err.status === 501) && err.status !== 408
    throw Object.assign(err, { answered: refused })
  }
}

// The answer comes when the backup is in place, and names the copy of what was there before.
export async function putBack(backupId: string, choice?: RestoreChoice): Promise<{ keptAs: string; needPassword: string[] }> {
  try {
    const res = await api.post<APIResponse<{ applies: string; kept_as: string; need_password?: string[] }>>(
      '/import/restore',
      { backup_id: backupId, ...choice },
      { timeout: BACKUP_TIMEOUT },
    )
    // Any other answer, a staged one or a proxy's page, does not say that the backup is in place.
    if (res.data.data?.applies !== 'now') throw new Error('not put back')
    return { keptAs: res.data.data.kept_as ?? '', needPassword: res.data.data.need_password ?? [] }
  } catch (e: any) {
    // A 502 or 504 is a proxy's answer, and the server may still be at work.
    if (!e?.response || [408, 502, 504].includes(e.response.status)) throw new Error('No answer yet. Reload the page to see the result.')
    throw await restoreFailure(e, 'Putting the backup back failed')
  }
}

// A 501 is the answer of a server that cannot restore, not a failure.
export async function getRestoreStatus(): Promise<RestoreStatus> {
  try {
    const res = await api.get<
      APIResponse<{
        applies?: string
        running?: boolean
        pending?: RestorePending | null
        last_result?: RestoreResult | null
      }>
    >('/import/restore')
    return {
      supported: true,
      live: res.data.data?.applies === 'now',
      running: res.data.data?.running === true,
      pending: res.data.data?.pending ?? null,
      lastResult: res.data.data?.last_result ?? null,
    }
  } catch (e: any) {
    if (e?.response?.status === 501) return { supported: false, pending: null, lastResult: null }
    throw await restoreFailure(e, 'Failed to read the restore status')
  }
}

// A 404 means nothing is staged any more, which is what the caller wanted.
export async function cancelRestore(): Promise<void> {
  try {
    await api.delete('/import/restore')
  } catch (e: any) {
    if (e?.response?.status === 404) return
    throw await restoreFailure(e, 'Failed to cancel the restore')
  }
}
