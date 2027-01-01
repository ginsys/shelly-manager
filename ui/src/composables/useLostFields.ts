import { ref } from 'vue'
import { getPasswordsToEnter, type LostPlace } from '@/api/passwords'

// The fields of one record whose saved value is gone, from the list of passwords to enter again. A failed
// read says so: its empty list is not "nothing is gone". templates holds the fields of each template by its
// name, for a line that shows the value of one.
export function useLostFields(kind: LostPlace['kind'], id: () => string | number) {
  const fields = ref<string[]>([])
  const failed = ref(false)
  const templates = ref(new Map<string, string[]>())
  // Only the latest read counts, and what was read for a record that was left is dropped.
  let reads = 0
  let record = ''

  async function read() {
    const mine = ++reads
    if (record !== String(id())) {
      record = String(id())
      fields.value = []
      failed.value = false
    }
    try {
      const { places } = await getPasswordsToEnter()
      if (mine !== reads) return
      fields.value = places.find((place) => place.kind === kind && String(place.id) === record)?.fields ?? []
      templates.value = new Map(places.filter((place) => place.kind === 'template').map((place) => [place.name, place.fields]))
      failed.value = false
    } catch {
      if (mine !== reads) return
      fields.value = []
      templates.value = new Map()
      failed.value = true
    }
  }

  return { fields, templates, failed, read }
}
