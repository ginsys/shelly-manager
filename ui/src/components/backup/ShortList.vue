<template>
  <ul>
    <li v-for="(item, n) in all ? items : items.slice(0, FIRST)" :key="n">
      <slot :item="item">{{ item }}</slot>
    </li>
  </ul>
  <button v-if="!all && items.length > FIRST" type="button" @click="all = true">Show all {{ items.length }}</button>
</template>

<script setup lang="ts" generic="T">
import { ref } from 'vue'

// A long list shows its first few entries, and the rest after a press.
defineProps<{ items: T[] }>()
const FIRST = 5
const all = ref(false)
</script>

<style scoped>
ul {
  margin: 4px 0;
  padding-left: 20px;
  overflow-wrap: anywhere;
}

button {
  padding: 4px 8px;
  border: 1px solid #d1d5db;
  border-radius: 4px;
  background: white;
  color: #374151;
  font-size: 0.75rem;
  cursor: pointer;
}
</style>
