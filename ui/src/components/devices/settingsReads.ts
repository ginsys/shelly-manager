import { ref } from 'vue'

// The reads of the settings into the manager that a device page's button started, by device, and what the
// page says of each. They are kept outside the page, so a person who leaves during a read and comes back
// cannot start a second one (ginsys/shelly-manager#1044).
export const settingsReads = ref<Record<number, { text: string; busy?: boolean; failed?: boolean }>>({})
