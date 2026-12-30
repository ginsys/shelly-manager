import { ref, computed } from 'vue'
import { defineStore } from 'pinia'
import {
  getDriftReports,
  getDriftTrends,
  resolveDriftTrend,
  generateDeviceDriftReport,
  computeDailyAggregates,
  listDriftCheckRuns,
  getDriftCheckRun,
  type DriftRun,
  type DriftReport,
  type DriftTrend,
  type DriftDailyAggregate
} from '@/api/drift'
import type { Metadata } from '@/api/types'

export const useDriftStore = defineStore('drift', () => {
  const reports = ref<DriftReport[]>([])
  const trends = ref<DriftTrend[]>([])
  const trendAggregateDays = ref(30)
  const loading = ref(false)
  const error = ref<string | null>(null)
  const reportMeta = ref<Metadata | undefined>(undefined)

  const trendAggregates = computed<DriftDailyAggregate[]>(() =>
    computeDailyAggregates(trends.value, trendAggregateDays.value)
  )

  // The checks are not kept here: the list on Past checks holds them.
  async function fetchRuns(limit?: number): Promise<DriftRun[]> {
    return listDriftCheckRuns(limit)
  }

  async function fetchRun(runId: number) {
    return getDriftCheckRun(runId)
  }

  // An action (resolveTrend, generateReport) rethrows its failure and leaves `error` and the lists alone:
  // `error` is the failure of the last list load, and the page that acted shows the failure of its own
  // action (ginsys/shelly-manager#701).
  async function fetchReports(limit = 50, deviceId?: number, reportType?: string) {
    loading.value = true
    error.value = null
    try {
      reports.value = await getDriftReports(limit, deviceId, reportType)
      reportMeta.value = undefined
    } catch (e: any) {
      error.value = e?.message || 'Failed to load drift reports'
      throw e
    } finally {
      loading.value = false
    }
  }

  // Per-path drift items (DriftTrend rows). Populates `trends` which the
  // "Past checks" page renders and the "Drift Trends" page aggregates.
  async function fetchTrends(resolved?: boolean, limit = 500, deviceId?: number) {
    loading.value = true
    error.value = null
    try {
      trends.value = await getDriftTrends(limit, resolved, deviceId)
    } catch (e: any) {
      error.value = e?.message || 'Failed to load drift trends'
      throw e
    } finally {
      loading.value = false
    }
  }

  async function resolveTrend(id: number) {
    loading.value = true
    try {
      await resolveDriftTrend(id)
      const index = trends.value.findIndex(t => t.id === id)
      if (index !== -1) {
        trends.value[index] = {
          ...trends.value[index],
          resolved: true,
          resolved_at: new Date().toISOString()
        }
      }
    } finally {
      loading.value = false
    }
  }

  async function generateReport(deviceId: number | string) {
    loading.value = true
    try {
      const report = await generateDeviceDriftReport(deviceId)
      reports.value = [report, ...reports.value]
      return report
    } finally {
      loading.value = false
    }
  }

  function setTrendAggregateDays(days: number) {
    trendAggregateDays.value = days
  }

  function clearError() {
    error.value = null
  }

  return {
    reports,
    trends,
    trendAggregates,
    trendAggregateDays,
    loading,
    error,
    reportMeta,
    fetchRuns,
    fetchRun,
    fetchReports,
    fetchTrends,
    resolveTrend,
    generateReport,
    setTrendAggregateDays,
    clearError
  }
})
