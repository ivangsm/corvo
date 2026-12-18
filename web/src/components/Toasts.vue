<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import { dismissToast, toastState } from '../lib/toast'
import type { ToastKind } from '../lib/toast'

const toasts = computed(() => toastState().items)

const styles: Record<ToastKind, { border: string; iconColor: string; icon: string; bg: string }> = {
  success: { border: 'border-emerald-500/40', iconColor: 'text-emerald-400', icon: 'check', bg: 'bg-emerald-500/10' },
  error: { border: 'border-red-500/45', iconColor: 'text-red-400', icon: 'alertTriangle', bg: 'bg-red-500/10' },
  warning: { border: 'border-amber-500/45', iconColor: 'text-amber-400', icon: 'alertTriangle', bg: 'bg-amber-500/10' },
  info: { border: 'border-sky-500/40', iconColor: 'text-sky-400', icon: 'info', bg: 'bg-sky-500/10' },
}
</script>

<template>
  <div
    class="pointer-events-none fixed bottom-4 right-4 sm:top-14 sm:bottom-auto z-[65] flex w-[380px] max-w-[calc(100vw-2rem)] flex-col gap-2"
    aria-live="polite"
    aria-atomic="false"
  >
    <div
      v-for="t in toasts"
      :key="t.id"
      class="pointer-events-auto flex items-start gap-3 rounded-xl border bg-ink-800/95 px-3.5 py-3 shadow-[0_14px_40px_rgba(0,0,0,0.55)] backdrop-blur animate-toast-in"
      :class="styles[t.kind].border"
      :role="t.kind === 'error' ? 'alert' : 'status'"
    >
      <span
        class="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full"
        :class="[styles[t.kind].bg, styles[t.kind].iconColor]"
      >
        <Icon :name="styles[t.kind].icon" :size="14" :stroke-width="2.2" />
      </span>
      <div class="min-w-0 flex-1">
        <p class="text-[13px] font-medium break-words text-mist-100">{{ t.message }}</p>
        <p v-if="t.detail" class="mt-0.5 text-[11px] break-words text-mist-400">{{ t.detail }}</p>
      </div>
      <button
        type="button"
        class="-mr-1 -mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 hover:bg-ink-700 hover:text-mist-100"
        aria-label="Dismiss notification"
        @click="dismissToast(t.id)"
      >
        <Icon name="x" :size="14" />
      </button>
    </div>
  </div>
</template>
