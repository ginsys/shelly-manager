import type { FirmwareVersion } from '../api/firmware'

// A first generation version is a build id ("20230913-114008/v1.14.0-gcb84623"). A second generation one is
// short already, and its date is at the start of its build id.
export function shortVersion(firmware: FirmwareVersion): string {
  return firmware.version.match(/^\d{8}-\d+\/v?(.+?)(?:-g[0-9a-f]+|@.*)?$/)?.[1] ?? firmware.version
}

export function datedVersion(firmware: FirmwareVersion): string {
  const date = (firmware.build || firmware.version).match(/^(\d{4})(\d{2})(\d{2})-/)
  return date ? `${shortVersion(firmware)} (${date[1]}-${date[2]}-${date[3]})` : shortVersion(firmware)
}
