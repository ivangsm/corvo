<script setup lang="ts">
import { computed } from 'vue'
import { avatarColor, initials } from '../lib/format'

const props = withDefaults(
  defineProps<{
    name?: string | null
    seed?: string | null
    size?: number
    title?: string
  }>(),
  { size: 26 },
)

const bg = computed(() => avatarColor(props.seed ?? props.name ?? ''))
const text = computed(() => initials(props.name))
const fontSize = computed(() => Math.max(9, Math.round(props.size * 0.4)))
</script>

<template>
  <span
    class="inline-flex shrink-0 select-none items-center justify-center rounded-full font-semibold text-white"
    :style="{
      backgroundColor: bg,
      width: size + 'px',
      height: size + 'px',
      fontSize: fontSize + 'px',
    }"
    :title="title ?? (name || 'Unassigned')"
    aria-hidden="true"
  >
    {{ text }}
  </span>
</template>
