// A stored status of "online" is a statement about the last time something read the device, and
// nothing on the server writes "offline" (ginsys/shelly-manager#755). So a device the manager has not
// seen for a day still reads "online" in the list. The list and the detail page show it as not seen
// recently instead, from `last_seen`, which every successful read does update.

export const LAST_SEEN_FRESH_MS = 24 * 3600 * 1000

export const NOT_SEEN_RECENTLY = 'not seen recently'

// A record loses its address when a search finds another device there (ginsys/shelly-manager#1153).
export const NO_ADDRESS = 'The address of this device is not known. Search for devices to find it.'

interface StatusFields {
  ip?: string
  status?: string
  last_seen?: string
  check_failed?: { at: string; reason: string }
}

export interface ShownStatus {
  label: string
  // The CSS class of the chip: the stored status, or `stale` for a stale "online".
  cssClass: string
  title?: string
}

export function shownDeviceStatus(device: StatusFields, now: number = Date.now()): ShownStatus {
  if (device.ip === '') return { label: 'address not known', cssClass: 'stale', title: NO_ADDRESS }
  const seen = Date.parse(device.last_seen ?? '')
  // A check that got no answer says more than the contact before it (ginsys/shelly-manager#1169).
  const failed = device.check_failed
  if (failed?.reason === 'no_answer' && !(seen > Date.parse(failed.at))) {
    const at = new Date(failed.at).toLocaleString()
    return { label: 'no answer', cssClass: 'stale', title: `No answer to the check at ${at}` }
  }
  const status = device.status || ''
  if (status !== 'online') return { label: status || 'unknown', cssClass: status }
  // An unreadable or zero time (the server's zero time is year 1) is older than any limit.
  if (Number.isNaN(seen) || now - seen > LAST_SEEN_FRESH_MS) {
    const when = Number.isNaN(seen) || seen < 0 ? 'never' : new Date(seen).toLocaleString()
    return { label: NOT_SEEN_RECENTLY, cssClass: 'stale', title: `Last seen: ${when}` }
  }
  return { label: 'online', cssClass: 'online' }
}
