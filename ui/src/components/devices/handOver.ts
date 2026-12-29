import type { SelectedDevice } from '@/stores/devices'

// The devices ticked on the Devices page, for Settings that differ. They are taken once, so that a
// reload never ticks them again after a send.
let handed: SelectedDevice[] = []

export function handOver(devices: SelectedDevice[]): void {
  handed = [...devices]
}

export function takeHandedOver(): SelectedDevice[] {
  const taken = handed
  handed = []
  return taken
}
