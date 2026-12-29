import type { SelectedDevice } from '@/stores/devices'

// The devices ticked on the Devices page, for Settings that differ. They are taken once, so that a
// reload never ticks them again after a send.
let handed: SelectedDevice[] = []

// The answer drops this hand-over only, never a later one.
export function handOver(devices: SelectedDevice[]): () => void {
  const mine = [...devices]
  handed = mine
  return () => {
    if (handed === mine) handed = []
  }
}

export function takeHandedOver(): SelectedDevice[] {
  const taken = handed
  handed = []
  return taken
}
