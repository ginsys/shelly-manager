<template>
  <div class="data-table">
    <table>
      <thead>
        <tr>
          <slot name="header" />
        </tr>
      </thead>
      <tbody>
        <tr v-if="loading">
          <td :colspan="cols">Loading…</td>
        </tr>
        <tr v-else-if="error">
          <td :colspan="cols" class="error" data-testid="error-state">{{ error }}</td>
        </tr>
        <tr v-else-if="rows.length === 0">
          <td :colspan="cols">{{ empty ?? 'No data' }}</td>
        </tr>
        <tr v-else v-for="row in rows" :key="rowKey(row)">
          <slot name="row" :row="row" />
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
defineProps<{ rows: any[]; loading?: boolean; error?: string; empty?: string; cols: number; rowKey: (r:any)=>string }>()
</script>

<style scoped>
.data-table { overflow-x: auto; }
.data-table table { width: 100%; border-collapse: collapse; }
/* The page gives the cells through the slots, so they are named as slotted content too. */
.data-table th, .data-table td, :slotted(th), :slotted(td) { text-align: left; padding: 8px; border-bottom: 1px solid #e5e7eb; }
.error { color: #b91c1c; }
</style>

