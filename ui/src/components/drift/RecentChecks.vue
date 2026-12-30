<template>
  <section class="recent" data-testid="recent-checks">
    <h2>Recent checks</h2>
    <p v-if="loading" class="hint">Loading the checks...</p>
    <div v-else-if="error" class="failed" role="alert">
      <span>{{ error }}</span>
      <button class="btn-small" data-testid="runs-retry" @click="load">Retry</button>
    </div>
    <p v-else-if="runs.length === 0" class="hint">No check yet.</p>
    <div v-else class="scroll" tabindex="0" role="region" aria-label="Recent checks">
      <table class="runs-table">
        <thead>
          <tr><th>Started</th><th>Result</th><th>Duration</th><th>Error</th></tr>
        </thead>
        <tbody>
          <template v-for="run in runs" :key="run.id">
            <tr class="run-row">
              <td>{{ new Date(run.started_at).toLocaleString() }}</td>
              <td>
                <span class="run-words">{{ statusWords(run) }}</span>
                <button
                  v-if="run.counts && run.counts.drifted + run.counts.errors > 0"
                  class="btn-small show-run"
                  :aria-expanded="openRuns.has(run.id)"
                  :data-testid="`run-show-${run.id}`"
                  @click="toggle(run.id)"
                >
                  {{ openRuns.has(run.id) ? 'Hide devices' : 'Show devices' }}
                </button>
              </td>
              <td>{{ formatDuration(run.duration) }}</td>
              <td>{{ run.error || '' }}</td>
            </tr>
            <tr v-if="openRuns.has(run.id)">
              <td colspan="4"><RunResult :run-id="run.id" /></td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useDriftStore } from '@/stores/drift'
import RunResult from '@/components/drift/RunResult.vue'
import type { DriftRun } from '@/api/drift'

const store = useDriftStore()
const runs = ref<DriftRun[]>([])
const loading = ref(true)
const error = ref('')

async function load() {
  loading.value = true
  error.value = ''
  try {
    runs.value = await store.fetchRuns()
  } catch (e: any) {
    error.value = `The recent checks could not be loaded: ${e?.message || 'unknown error'}`
  } finally {
    loading.value = false
  }
}

// The checks whose devices are shown.
const openRuns = reactive(new Set<number>())

function toggle(id: number) {
  if (!openRuns.delete(id)) openRuns.add(id)
}

// A completed check says what it found: one that could not check a device must not read as all well.
function statusWords(run: DriftRun): string {
  const counts = run.counts
  if (run.status !== 'completed' || !counts) return run.status
  const found = [
    counts.in_sync ? `${counts.in_sync} in sync` : '',
    counts.drifted ? `${counts.drifted} drifted` : '',
    counts.errors ? `${counts.errors} could not be checked` : '',
    counts.no_settings ? `${counts.no_settings} without saved settings` : '',
    counts.left_out ? `${counts.left_out} left out (the check ended early)` : '',
  ].filter(Boolean)
  return `Completed: ${found.join(', ') || 'no devices'}`
}

// A run's duration comes in nanoseconds.
function formatDuration(ns: number | null | undefined): string {
  if (ns === null || ns === undefined) return ''
  const ms = ns / 1e6
  if (ms < 1000) return `${Math.round(ms)} ms`
  const s = ms / 1000
  if (s < 60) return `${s.toFixed(1)} s`
  return `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`
}

onMounted(load)
</script>

<style scoped>
.recent { margin-bottom: 24px; }
h2 { font-size: 16px; margin: 0 0 8px; }
.hint { margin: 0; font-size: 13px; color: #64748b; }
.failed { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 8px 12px; background: #fee2e2; color: #b91c1c; border-radius: 6px; font-size: 14px; }
.scroll { overflow-x: auto; background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; }
.runs-table { width: 100%; border-collapse: collapse; font-size: 13px; }
.runs-table th,
.runs-table td { padding: 6px 8px; text-align: left; border-bottom: 1px solid #f1f5f9; }
.runs-table th { color: #6b7280; font-size: 12px; text-transform: uppercase; }
.btn-small { padding: 4px 10px; border: 1px solid #cbd5e1; background: #fff; border-radius: 6px; cursor: pointer; }
.show-run { margin-left: 8px; }
</style>
