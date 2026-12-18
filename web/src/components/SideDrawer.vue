<script setup lang="ts">
import { onBeforeUnmount, watch } from 'vue'
import Icon from './Icon.vue'
import { isTopOverlay, popOverlay, pushOverlay } from '../lib/overlay'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    subtitle?: string
    widthClass?: string
  }>(),
  { widthClass: 'w-full max-w-[600px]' },
)

const emit = defineEmits<{ (e: 'close'): void }>()

let overlayId: symbol | null = null

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && overlayId && isTopOverlay(overlayId)) {
    e.stopPropagation()
    emit('close')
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
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="fixed inset-0 z-[90]" role="dialog" aria-modal="true" :aria-label="title">
      <div class="absolute inset-0 bg-black/55 backdrop-blur-[1px] animate-fade-in" @click="emit('close')"></div>
      <aside
        class="absolute inset-y-0 right-0 flex flex-col border-l border-ink-600 bg-ink-850 shadow-[-18px_0_60px_rgba(0,0,0,0.5)] animate-drawer-in"
        :class="widthClass"
      >
        <header class="flex items-start justify-between gap-4 border-b border-ink-700 bg-ink-800/70 px-5 py-3.5">
          <div class="min-w-0">
            <div class="truncate text-sm font-semibold text-mist-100">{{ title }}</div>
            <div v-if="subtitle" class="mt-0.5 truncate text-xs text-mist-400">{{ subtitle }}</div>
          </div>
          <div class="flex shrink-0 items-center gap-1">
            <slot name="header-actions" />
            <button
              type="button"
              class="icon-btn"
              aria-label="Close panel"
              title="Close (Esc)"
              @click="emit('close')"
            >
              <Icon name="x" :size="18" />
            </button>
          </div>
        </header>
        <div class="min-h-0 flex-1 overflow-y-auto">
          <slot />
        </div>
        <footer v-if="$slots.footer" class="border-t border-ink-700 bg-ink-800/70 px-5 py-3">
          <slot name="footer" />
        </footer>
      </aside>
    </div>
  </Teleport>
</template>
