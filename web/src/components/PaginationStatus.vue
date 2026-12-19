<script setup lang="ts">
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'

defineProps<{
  loaded: number
  label: string
  truncated: boolean
  hasMore: boolean
  loadingMore: boolean
  error?: string
}>()

defineEmits<{
  (e: 'load-more'): void
}>()
</script>

<template>
  <div v-if="truncated || error" class="mt-3 space-y-2">
    <div
      v-if="truncated"
      class="flex flex-wrap items-center gap-3 rounded-xl border border-ink-700 bg-ink-900/50 px-4 py-3"
      role="status"
      aria-live="polite"
    >
      <p class="min-w-0 flex-1 text-xs text-mist-300">
        Showing {{ loaded }} {{ label }} from a truncated page.
        <span v-if="hasMore">More are available.</span>
      </p>
      <button
        v-if="hasMore"
        type="button"
        class="btn btn-secondary btn-sm"
        :disabled="loadingMore"
        @click="$emit('load-more')"
      >
        <Spinner v-if="loadingMore" :size="13" />
        <Icon v-else name="plus" :size="14" />
        {{ loadingMore ? 'Loading…' : 'Load more' }}
      </button>
    </div>
    <p v-if="error" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
      {{ error }}
    </p>
  </div>
</template>
