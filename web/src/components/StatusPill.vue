<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import StatusIcon from './StatusIcon.vue'
import { statusDescription, statusStyle } from '../lib/format'

const props = withDefaults(
  defineProps<{
    status: string
    size?: 'xs' | 'sm' | 'md'
  }>(),
  { size: 'sm' },
)

const st = computed(() => statusStyle(props.status))
const desc = computed(() => statusDescription(props.status))
const sizing = computed(() => {
  if (props.size === 'xs') return 'text-[10px] px-1.5 py-[1px] gap-1'
  if (props.size === 'md') return 'text-xs px-2.5 py-1 gap-1.5'
  return 'text-[11px] px-2 py-[3px] gap-1.5'
})
const iconSize = computed(() => (props.size === 'xs' ? 12 : props.size === 'md' ? 17 : 14))

const pill = ref<HTMLElement | null>(null)
const tooltipOpen = ref(false)
const tooltipPos = ref({ left: 0, top: 0, placement: 'bottom' as 'top' | 'bottom' })

function showTooltip() {
  const el = pill.value
  if (!el || typeof window === 'undefined') return
  const rect = el.getBoundingClientRect()
  const openUp = rect.bottom + 120 > window.innerHeight
  const margin = 150
  const left = Math.min(Math.max(rect.left + rect.width / 2, margin), Math.max(margin, window.innerWidth - margin))
  tooltipPos.value = {
    left,
    top: openUp ? rect.top - 8 : rect.bottom + 8,
    placement: openUp ? 'top' : 'bottom',
  }
  tooltipOpen.value = true
}

function hideTooltip() {
  tooltipOpen.value = false
}

function onViewportChange() {
  hideTooltip()
}

onMounted(() => {
  if (typeof window === 'undefined') return
  window.addEventListener('scroll', onViewportChange, true)
  window.addEventListener('resize', onViewportChange)
})

onBeforeUnmount(() => {
  if (typeof window === 'undefined') return
  window.removeEventListener('scroll', onViewportChange, true)
  window.removeEventListener('resize', onViewportChange)
})
</script>

<template>
  <span
    ref="pill"
    tabindex="0"
    class="inline-flex max-w-full items-center rounded-md font-semibold leading-tight whitespace-nowrap focus-visible:outline-2 focus-visible:outline-offset-2"
    :class="sizing"
    :style="{ color: st.color, backgroundColor: st.bg, boxShadow: `inset 0 0 0 1px ${st.border}` }"
    :aria-label="`${st.label}: ${desc}`"
    @mouseenter="showTooltip"
    @mouseleave="hideTooltip"
    @focus="showTooltip"
    @blur="hideTooltip"
  >
    <StatusIcon :status="status" :size="iconSize" />
    <span class="truncate">{{ st.label }}</span>
    <Teleport to="body">
      <div
        v-if="tooltipOpen"
        class="pointer-events-none fixed z-[120] w-[270px] rounded-lg border border-ink-600 bg-ink-800 px-3 py-2 text-left shadow-[0_12px_32px_rgba(0,0,0,0.55)]"
        :style="{
          left: tooltipPos.left + 'px',
          top: tooltipPos.top + 'px',
          transform: tooltipPos.placement === 'top' ? 'translate(-50%, -100%)' : 'translateX(-50%)',
        }"
        role="tooltip"
      >
        <p class="text-[11px] font-semibold" :style="{ color: st.color }">{{ st.label }}</p>
        <p class="mt-0.5 text-[11px] leading-relaxed font-normal text-mist-300">{{ desc }}</p>
      </div>
    </Teleport>
  </span>
</template>
