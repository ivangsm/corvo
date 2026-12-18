<script setup lang="ts">
import Icon from './Icon.vue'

withDefaults(
  defineProps<{
    message: string
    retryLabel?: string
    tone?: 'error' | 'warning' | 'info' | 'success'
    showRetry?: boolean
  }>(),
  { tone: 'error', retryLabel: 'Retry', showRetry: false },
)

const emit = defineEmits<{ (e: 'retry'): void }>()

const tones = {
  error: 'border-red-500/35 bg-red-500/10 text-red-200',
  warning: 'border-amber-500/35 bg-amber-500/10 text-amber-200',
  info: 'border-sky-500/35 bg-sky-500/10 text-sky-200',
  success: 'border-emerald-500/35 bg-emerald-500/10 text-emerald-200',
}
</script>

<template>
  <div class="flex items-start gap-2.5 rounded-lg border px-3.5 py-2.5 text-[13px]" :class="tones[tone]" role="alert">
    <Icon
      :name="tone === 'success' ? 'check' : tone === 'info' ? 'info' : 'alertTriangle'"
      :size="16"
      :stroke-width="2"
      class="mt-0.5 shrink-0"
    />
    <div class="min-w-0 flex-1 break-words">
      <slot>{{ message }}</slot>
    </div>
    <button
      v-if="showRetry"
      type="button"
      class="shrink-0 rounded-md border border-white/20 px-2 py-0.5 text-xs font-medium hover:bg-white/10"
      @click="emit('retry')"
    >
      {{ retryLabel }}
    </button>
  </div>
</template>
