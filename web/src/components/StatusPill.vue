<script setup lang="ts">
import { computed } from 'vue'
import { statusStyle } from '../lib/format'

const props = withDefaults(
  defineProps<{
    status: string
    size?: 'xs' | 'sm' | 'md'
  }>(),
  { size: 'sm' },
)

const st = computed(() => statusStyle(props.status))
const sizing = computed(() => {
  if (props.size === 'xs') return 'text-[10px] px-1.5 py-[1px] gap-1'
  if (props.size === 'md') return 'text-xs px-2.5 py-1 gap-1.5'
  return 'text-[11px] px-2 py-[3px] gap-1.5'
})
const dotSize = computed(() => (props.size === 'xs' ? '5px' : '6px'))
</script>

<template>
  <span
    class="inline-flex max-w-full items-center rounded-md font-semibold leading-tight whitespace-nowrap"
    :class="sizing"
    :style="{ color: st.color, backgroundColor: st.bg, boxShadow: `inset 0 0 0 1px ${st.border}` }"
    :title="`Status: ${st.label}`"
  >
    <span class="shrink-0 rounded-full" :style="{ width: dotSize, height: dotSize, backgroundColor: st.color }" />
    <span class="truncate">{{ st.label }}</span>
  </span>
</template>
