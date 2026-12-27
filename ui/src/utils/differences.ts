import type { KeptComparison } from '@/api/configNew'

// What a device page says of its settings, in its head, on its tab, on the Overview and above the table. All of it
// comes from one comparison, the one of the last reading, so the page never gives two numbers.
export const CHECKING = 'Checking for differences...'

export const differsWords = (count: number): string =>
  count === 0 ? 'No difference found' : count === 1 ? '1 setting differs' : `${count} settings differ`

// The verdict without a date. A reading that was never made, or one the server cannot compare, gives none.
export function verdict(comparison: KeptComparison | null): string {
  if (!comparison) return 'Difference not known'
  if (!comparison.reason && !comparison.lines.some((line) => line.state !== 'not_set')) return 'Nothing set here yet'
  if (comparison.reason || !comparison.read_at) return 'Difference not known'
  return differsWords(comparison.differs)
}

export const readDate = (comparison: KeptComparison | null | undefined): string =>
  comparison?.read_at ? new Date(comparison.read_at).toLocaleString() : ''
