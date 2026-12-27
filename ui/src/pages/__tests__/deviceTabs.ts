import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h, ref } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import DeviceSettingsTab from '../DeviceSettingsTab.vue'
import DeviceHistoryTab from '../DeviceHistoryTab.vue'
import { afterApply, settingsReads } from '@/components/devices/settingsReads'

// The Settings and History tabs side by side, wired as the device page wires them, for the tests of what one
// does to the other.
export const DeviceTabs = defineComponent({
  setup() {
    const route = useRoute()
    const editing = ref(false)
    return () => [
      h(DeviceSettingsTab, { onEditing: (open: boolean) => (editing.value = open) }),
      h(DeviceHistoryTab, { key: String(route.params.id), deviceId: String(route.params.id), editing: editing.value }),
    ]
  },
})

// A router view keyed as the app keys it: another device gets a page of its own.
export const AsTheApp = defineComponent({
  setup() {
    const route = useRoute()
    return () => h(RouterView, { key: `/devices/${route.params.id}` })
  },
})

// What the app keeps about reads across pages; a test starts without it.
export function forgetReads() {
  settingsReads.value.clear()
  afterApply.value.clear()
}

// Writes into the body a save sends, as the lines of the settings table do.
export async function write(wrapper: VueWrapper<any>, body: Record<string, unknown>) {
  const table = wrapper.getComponent({ name: 'DeviceSettingsTable' })
  for (const [key, value] of Object.entries(body)) table.vm.$emit('set', [key], value)
  await flushPromises()
}
