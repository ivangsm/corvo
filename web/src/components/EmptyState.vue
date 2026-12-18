<script setup lang="ts">
import Icon from './Icon.vue'

withDefaults(
  defineProps<{
    icon?: string
    title: string
    description?: string
    compact?: boolean
  }>(),
  { icon: 'inbox', compact: false },
)
</script>

<template>
  <div
    class="flex flex-col items-center justify-center rounded-xl border border-dashed border-ink-600/80 bg-ink-850/40 text-center"
    :class="compact ? 'px-4 py-8' : 'px-6 py-14'"
  >
    <span class="mb-3 flex h-11 w-11 items-center justify-center rounded-xl border border-ink-600 bg-ink-800 text-mist-400">
      <Icon :name="icon" :size="20" />
    </span>
    <h3 class="text-sm font-semibold text-mist-100">{{ title }}</h3>
    <p v-if="description" class="mt-1 max-w-md text-xs leading-relaxed text-mist-400">{{ description }}</p>
    <div v-if="$slots.default" class="mt-4 flex flex-wrap items-center justify-center gap-2">
      <slot />
    </div>
  </div>
</template>
