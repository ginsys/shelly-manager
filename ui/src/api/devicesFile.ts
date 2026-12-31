// One file of all devices with their settings and all templates: see docs/guides/devices-file.md.
import api from './client'
import { errorEnvelopeDetails, errorEnvelopeMessage } from './errorBody'
import { downloadBlobWithName } from './export'
import type { APIResponse } from './types'

export interface DevicesDifference {
  kind: 'device' | 'template'
  name: string
  /** What a choice to replace names. */
  key: string
  fields: string[]
  lost_passwords?: string[]
  replaced: boolean
}

export interface DevicesImportReport {
  new_devices: string[]
  new_templates: string[]
  different: DevicesDifference[]
  same_devices: number
  same_templates: number
  followers: string[]
  send_again: string[]
  need_password: string[]
  unreadable_templates: string[]
}

export interface DevicesImportChoice {
  replace_devices: string[]
  replace_templates: string[]
}

/** The most the server takes, with the request around the file. */
export const DEVICES_FILE_LIMIT_MB = 10

// The server ends such a request after 30 seconds; the client's ten do not cover that.
const TIMEOUT = 35_000

export function downloadDevicesFile(format: 'yaml' | 'json', includePasswords: boolean) {
  return downloadBlobWithName(() =>
    api.post('/devices-file', { format, include_passwords: includePasswords }, { responseType: 'blob', timeout: TIMEOUT }),
  )
}

/** A failed check or import. `refused`: the server said no, so nothing was written; else it is not known. */
export class DevicesFileError extends Error {
  constructor(message: string, readonly refused: boolean) {
    super(message)
  }
}

async function report(request: () => Promise<{ data: APIResponse<DevicesImportReport> }>): Promise<DevicesImportReport> {
  let answer: DevicesImportReport | undefined
  try {
    answer = (await request()).data?.data
  } catch (e: any) {
    const status: number | undefined = e?.response?.status
    const said =
      (await errorEnvelopeDetails(e?.response?.data)) ?? (await errorEnvelopeMessage(e?.response?.data))
    const fallback = status ? `The server answered ${status}.` : 'No answer from the server.'
    throw new DevicesFileError(said ?? fallback, !!status && status < 500 && status !== 408)
  }
  // A success answer of something else, a proxy's page for one: what happened is not known.
  if (!answer?.different) throw new DevicesFileError('The server sent no report.', false)
  return answer
}

export function checkDevicesFile(file: string, choice: DevicesImportChoice, signal: AbortSignal) {
  return report(() => api.post('/devices-file/check', { file, ...choice }, { timeout: TIMEOUT, signal }))
}

export function importDevicesFile(file: string, choice: DevicesImportChoice) {
  return report(() => api.post('/devices-file/import', { file, ...choice }, { timeout: TIMEOUT }))
}
