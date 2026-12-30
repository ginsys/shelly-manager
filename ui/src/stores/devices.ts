import { defineStore } from 'pinia'
import { listDevices } from '@/api/devices'
import type { Device } from '@/api/types'
import { SETTINGS_ORDER, settingsKind } from '@/utils/settingsSent'
import { shownDeviceStatus } from '@/utils/deviceStatus'

type SortField = keyof Device | 'last_seen' | 'settings'
type SortDir = 'asc' | 'desc'
// The devices that the buttons above the table can show alone.
export type SettingsFilter = 'not-sent' | 'drifted' | 'check-failed'

// What the bulk dialog shows about a picked device. It is taken from the row at the moment of
// the tick, so a device on another page or filtered out of the list is still named.
export interface SelectedDevice {
  id: number
  name: string
  ip: string
}

interface DevicesState {
  // Every device. Filter, search, sort and pages are applied here, in the browser, in that order.
  items: Device[]
  page: number
  pageSize: number
  loading: boolean
  error: string | null
  search: string
  sort: { field: SortField; dir: SortDir } | null
  // Show only the devices whose saved settings were not sent, only the drifted ones, or only those
  // that the last check could not read.
  shownOnly: SettingsFilter | null
  // Devices picked for a bulk operation, by id, in the order they were ticked. The list is paged,
  // so the selection outlives a page change.
  selected: Map<number, { name: string; ip: string }>
  // True while `checkSelection` waits for the server, and how many ticked devices its last pass
  // removed because the server no longer has them. The bulk dialog shows both.
  checkingSelection: boolean
  removedFromSelection: number
  // Column visibility preferences
  visibleColumns: {
    select: boolean
    name: boolean
    ip: boolean
    mac: boolean
    type: boolean
    status: boolean
    settings: boolean
    last_seen: boolean
    firmware: boolean
    reservation: boolean
    actions: boolean
  }
}

// The load whose answer may still be applied (see `fetchDevices`). Not state: nothing renders it.
let latestLoad = 0
// The same rule for `checkSelection`: only the newest check may end the "checking" state or show a count.
let latestCheck = 0
// How many loads have put rows on the page. A check that saw one land while it waited knows the rows
// changed under it; a failed load changes none.
let loadsLanded = 0

export const useDevicesStore = defineStore('devices', {
  state: (): DevicesState => ({
    items: [],
    page: 1,
    pageSize: 25,
    loading: false,
    error: null,
    search: '',
    sort: null,
    shownOnly: null,
    selected: new Map(),
    checkingSelection: false,
    removedFromSelection: 0,
    // All columns visible by default
    visibleColumns: {
      select: true,
      name: true,
      ip: true,
      mac: true,
      type: true,
      status: true,
      settings: true,
      last_seen: true,
      firmware: true,
      reservation: true,
      actions: true
    }
  }),

  getters: {
    selectedIds(state): number[] {
      return [...state.selected.keys()]
    },

    selectedCount(state): number {
      return state.selected.size
    },

    selectedDevices(state): SelectedDevice[] {
      return [...state.selected].map(([id, d]) => ({ id, name: d.name, ip: d.ip }))
    },

    notSentItems(state): Device[] {
      return state.items.filter((d) => settingsKind(d) === 'not-sent')
    },

    driftedItems(state): Device[] {
      return state.items.filter((d) => settingsKind(d) === 'drifted')
    },

    // Whatever the column says about them: a drifted or a not sent device can be one too.
    checkFailedItems(state): Device[] {
      return state.items.filter((d) => d.check_failed)
    },

    // Every device, or those that the pressed button shows alone.
    shownItems(state): Device[] {
      if (!state.shownOnly) return state.items
      const only = { 'not-sent': this.notSentItems, drifted: this.driftedItems, 'check-failed': this.checkFailedItems }
      return only[state.shownOnly]
    },

    filteredItems(state): Device[] {
      const items: Device[] = this.shownItems
      if (!state.search) return items
      const s = state.search.toLowerCase()
      // A MAC is stored without separators and typed with them, so both sides are also compared
      // without. Only for a search that can be a MAC. Dots count only after a first group of four,
      // which no IP address has.
      const bare = (text: string) => text.replace(/[:.\- ]/g, '')
      const mac = /^([0-9a-f:\- ]+|[0-9a-f]{4}\.[0-9a-f.]*)$/.test(s) ? bare(s) : ''
      return items.filter(d => {
        return (
          d.name?.toLowerCase().includes(s) ||
          d.hostname?.toLowerCase().includes(s) ||
          d.description?.toLowerCase().includes(s) ||
          d.ip?.toLowerCase().includes(s) ||
          d.mac?.toLowerCase().includes(s) ||
          (mac !== '' && bare(d.mac?.toLowerCase() ?? '').includes(mac)) ||
          d.type?.toLowerCase().includes(s)
        )
      })
    },

    sortedItems(): Device[] {
      const items = [...this.filteredItems]
      if (!this.sort) return items

      const { field, dir } = this.sort
      return items.sort((a, b) => {
        let aVal: any = a[field as keyof Device]
        let bVal: any = b[field as keyof Device]

        if (field === 'settings') {
          aVal = SETTINGS_ORDER.indexOf(settingsKind(a))
          bVal = SETTINGS_ORDER.indexOf(settingsKind(b))
        }

        // The word on screen, which can differ from the stored status.
        if (field === 'status') {
          aVal = shownDeviceStatus(a).label
          bVal = shownDeviceStatus(b).label
        }

        // Handle last_seen special case
        if (field === 'last_seen') {
          aVal = a.last_seen ? new Date(a.last_seen).getTime() : 0
          bVal = b.last_seen ? new Date(b.last_seen).getTime() : 0
        }

        if (aVal == null) return dir === 'asc' ? 1 : -1
        if (bVal == null) return dir === 'asc' ? -1 : 1

        if (typeof aVal === 'string') {
          const cmp = aVal.localeCompare(bVal)
          return dir === 'asc' ? cmp : -cmp
        }

        return dir === 'asc' ? (aVal > bVal ? 1 : -1) : (aVal < bVal ? 1 : -1)
      })
    },

    totalPages(state): number {
      return Math.max(1, Math.ceil(this.sortedItems.length / state.pageSize))
    },

    hasNext(state): boolean {
      return state.page < this.totalPages
    },

    // The rows on screen.
    pageItems(state): Device[] {
      const start = (state.page - 1) * state.pageSize
      return this.sortedItems.slice(start, start + state.pageSize)
    }
  },

  actions: {
    async fetchDevices() {
      // Only the newest load may land: a refresh while an older load is still running must not be
      // overwritten by the older answer.
      const mine = ++latestLoad
      this.loading = true
      this.error = null
      try {
        const { items } = await listDevices({ all: true })
        if (mine !== latestLoad) return
        this.items = items
        loadsLanded++
        // A device ticked earlier may have been renamed or moved: its row is the newest word.
        for (const d of items) {
          if (this.selected.has(d.id)) this.selected.set(d.id, { name: d.name || '', ip: d.ip || '' })
        }
        // Nothing left to show ends the filter; the page never points past the end.
        // The typed search stays.
        if (this.shownOnly && this.shownItems.length === 0) {
          this.shownOnly = null
          this.page = 1
        }
        this.page = Math.min(this.page, this.totalPages)
      } catch (e: any) {
        if (mine !== latestLoad) return
        this.error = e?.message || 'Failed to load devices'
      } finally {
        if (mine === latestLoad) this.loading = false
      }
    },

    setPage(page: number) {
      if (page > 0) this.page = page
    },

    setPageFromQuery(pageStr: string | null | undefined) {
      if (!pageStr) {
        this.page = 1
        return
      }
      const parsed = parseInt(pageStr, 10)
      if (isNaN(parsed) || parsed < 1) {
        this.page = 1
      } else {
        this.page = parsed
      }
    },

    setPageSize(size: number) {
      if ([10, 25, 50, 100].includes(size)) {
        this.pageSize = size
        this.page = 1 // Reset to first page when changing page size
        // Persist to localStorage
        localStorage.setItem('devices.pageSize', String(size))
      }
    },

    setSearch(search: string) {
      this.search = search
      this.page = 1
    },

    // The buttons of the line above the table clear the search both ways: each view then holds
    // what the button says, every device that the line counts or every device.
    showOnly(filter: SettingsFilter | null) {
      this.search = ''
      this.shownOnly = filter
      this.page = 1
    },

    toggleSort(field: SortField) {
      if (!this.sort || this.sort.field !== field) {
        this.sort = { field, dir: 'asc' }
      } else if (this.sort.dir === 'asc') {
        this.sort = { field, dir: 'desc' }
      } else {
        this.sort = null
      }
    },

    isSelected(id: number): boolean {
      return this.selected.has(id)
    },

    toggleSelect(device: Device) {
      if (this.selected.has(device.id)) {
        this.selected.delete(device.id)
      } else {
        this.selected.set(device.id, { name: device.name || '', ip: device.ip || '' })
      }
    },

    // Adds the given devices to the selection; the others stay as they were.
    selectAll(devices: Device[]) {
      for (const d of devices) {
        if (!this.selected.has(d.id)) {
          this.selected.set(d.id, { name: d.name || '', ip: d.ip || '' })
        }
      }
    },

    deselect(ids: number[]) {
      for (const id of ids) this.selected.delete(id)
    },

    // Run when the bulk dialog opens, the one place the selection is sent. A ticked device that is not
    // on the shown page may have gone since the list was read, so only the server can say: ask for the
    // whole list once (page size 0), drop the ticked devices it no longer lists, and refresh the name
    // and address of the others. A failed request keeps every device (the bulk answer reports them).
    // A device unticked or cleared while the answer was pending stays out.
    async checkSelection() {
      const mine = ++latestCheck
      this.removedFromSelection = 0
      // The rows are the newest word only while no load is running: a load in flight may be about to
      // drop a device, so then every ticked device is asked about. And once a load has landed while
      // the check waited, its rows beat the check's answer for the devices they list.
      const landedAtStart = loadsLanded
      const onPage = this.loading ? new Set<number>() : new Set(this.pageItems.map((d) => d.id))
      const ids = [...this.selected.keys()].filter((id) => !onPage.has(id))
      if (ids.length === 0) {
        this.checkingSelection = false
        return
      }
      this.checkingSelection = true
      try {
        // One request for the whole fleet, never one per device: the server counts every request of
        // a client against the bulk limit, so a probe per ticked device could exhaust it.
        let listed: Map<number, Device>
        try {
          const { items } = await listDevices({ page: 1, pageSize: 0 })
          listed = new Map(items.map((d) => [d.id, d]))
        } catch {
          return // keep every ticked device; the bulk answer reports any that are gone
        }
        if (mine !== latestCheck) return
        let removed = 0
        const nowOnPage = loadsLanded === landedAtStart ? new Set<number>() : new Set(this.items.map((d) => d.id))
        for (const id of ids) {
          if (!this.selected.has(id) || nowOnPage.has(id)) continue
          const d = listed.get(id)
          if (d) {
            this.selected.set(id, { name: d.name || '', ip: d.ip || '' })
          } else {
            this.selected.delete(id)
            removed++
          }
        }
        this.removedFromSelection = removed
      } finally {
        if (mine === latestCheck) this.checkingSelection = false
      }
    },

    clearSelection() {
      this.removedFromSelection = 0
      this.selected.clear()
    },

    toggleColumn(column: keyof DevicesState['visibleColumns']) {
      this.visibleColumns[column] = !this.visibleColumns[column]
      // A selection nobody can see must not stay armed for a bulk operation.
      if (column === 'select' && !this.visibleColumns.select) this.clearSelection()
      // Persist to localStorage
      localStorage.setItem('devices.visibleColumns', JSON.stringify(this.visibleColumns))
    },

    loadPreferences() {
      // Load page size preference
      const savedPageSize = localStorage.getItem('devices.pageSize')
      if (savedPageSize) {
        const size = parseInt(savedPageSize, 10)
        if ([10, 25, 50, 100].includes(size)) {
          this.pageSize = size
        }
      }

      // Load column visibility preferences
      const savedColumns = localStorage.getItem('devices.visibleColumns')
      if (savedColumns) {
        try {
          const cols = JSON.parse(savedColumns)
          this.visibleColumns = { ...this.visibleColumns, ...cols }
        } catch (e) {
          // Ignore parse errors
        }
      }
    },

    nextPage() {
      if (this.hasNext) this.page += 1
    },

    prevPage() {
      if (this.page > 1) this.page -= 1
    },

    clearError() {
      this.error = null
    }
  }
})
