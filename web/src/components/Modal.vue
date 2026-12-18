<script setup lang="ts">
import { onBeforeUnmount, watch } from 'vue'
import Icon from './Icon.vue'
import { isTopOverlay, popOverlay, pushOverlay } from '../lib/overlay'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    subtitle?: string
    maxWidth?: string
    closeable?: boolean
  }>(),
  { maxWidth: 'max-w-lg', closeable: true },
)

const emit = defineEmits<{ (e: 'close'): void }>()

let overlayId: symbol | null = null

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && overlayId && isTopOverlay(overlayId)) {
    e.stopPropagation()
    if (props.closeable) emit('close')
  }
}

function attach() {
  if (overlayId) return
  overlayId = pushOverlay()
  window.addEventListener('keydown', onKeydown)
}

function detach() {
  if (!overlayId) return
  popOverlay(overlayId)
  window.removeEventListener('keydown', onKeydown)
  overlayId = null
}

watch(
  () => props.open,
  (open) => {
    if (open) attach()
    else detach()
  },
  { immediate: true },
)

onBeforeUnmount(detach)

function onBackdrop() {
  if (props.closeable) emit('close')
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="fixed inset-0 z-[100] overflow-y-auto" role="dialog" aria-modal="true" :aria-label="title">
      <div class="fixed inset-0 bg-black/65 backdrop-blur-[2px] animate-fade-in" @click="onBackdrop"></div>
      <div class="relative flex min-h-full items-start justify-center p-4 pt-[7vh] pb-10">
        <div
          class="relative w-full rounded-xl border border-ink-600 bg-ink-800 shadow-[0_24px_70px_rgba(0,0,0,0.6)] animate-pop-in"
          :class="maxWidth"
          @click.stop
        >
          <div class="flex items-start justify-between gap-4 border-b border-ink-700 px-5 py-4">
            <div class="min-w-0">
              <h2 class="truncate text-base font-semibold text-mist-100">{{ title }}</h2>
              <p v-if="subtitle" class="mt-0.5 text-xs text-mist-400">{{ subtitle }}</p>
            </div>
            <button
              v-if="closeable"
              type="button"
              class="icon-btn -mr-1 -mt-1"
              aria-label="Close dialog"
              title="Close (Esc)"
              @click="emit('close')"
            >
              <Icon name="x" :size="17" />
            </button>
          </div>
          <div class="px-5 py-4">
            <slot />
          </div>
          <div v-if="$slots.footer" class="flex flex-wrap items-center justify-end gap-2 border-t border-ink-700 px-5 py-3.5">
            <slot name="footer" />
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>
