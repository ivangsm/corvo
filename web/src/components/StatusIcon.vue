<script setup lang="ts">
import { computed } from 'vue'
import { statusDescription, statusProgress, statusStyle } from '../lib/format'

const props = withDefaults(
  defineProps<{
    status: string
    size?: number
  }>(),
  { size: 16 },
)

const st = computed(() => statusStyle(props.status))
const progress = computed(() => statusProgress(props.status))
const description = computed(() => statusDescription(props.status))

const piePath = computed(() => {
  const percent = Math.min(100, Math.max(0, progress.value.percent))
  if (percent <= 0) return ''
  if (percent >= 100) return ''
  const cx = 12
  const cy = 12
  const r = 8.5
  const radians = ((percent / 100) * 360 - 90) * (Math.PI / 180)
  const x = cx + r * Math.cos(radians)
  const y = cy + r * Math.sin(radians)
  const largeArc = percent > 50 ? 1 : 0
  return `M ${cx} ${cy} L ${cx} ${cy - r} A ${r} ${r} 0 ${largeArc} 1 ${x.toFixed(3)} ${y.toFixed(3)} Z`
})

const ariaLabel = computed(() => `Status: ${st.value.label} — ${description.value}`)
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    role="img"
    :aria-label="ariaLabel"
    class="shrink-0"
  >
    <title>{{ ariaLabel }}</title>

    <template v-if="progress.kind === 'dashed'">
      <circle
        cx="12"
        cy="12"
        r="8.5"
        fill="none"
        :stroke="st.color"
        stroke-width="2"
        stroke-linecap="round"
        stroke-dasharray="3.1 3.2"
        opacity="0.9"
      />
    </template>

    <template v-else-if="progress.kind === 'check'">
      <circle cx="12" cy="12" r="10" :fill="st.color" />
      <path
        d="m7.3 12.4 3.1 3.1 6.3-6.5"
        fill="none"
        stroke="#ffffff"
        stroke-width="2.4"
        stroke-linecap="round"
        stroke-linejoin="round"
      />
    </template>

    <template v-else-if="progress.kind === 'cancelled'">
      <circle cx="12" cy="12" r="8.5" fill="none" :stroke="st.color" stroke-width="1.9" opacity="0.75" />
      <path
        d="m8.6 8.6 6.8 6.8M15.4 8.6l-6.8 6.8"
        fill="none"
        :stroke="st.color"
        stroke-width="2.2"
        stroke-linecap="round"
      />
    </template>

    <template v-else>
      <path v-if="piePath" :d="piePath" :fill="st.color" />
      <circle cx="12" cy="12" r="8.5" fill="none" :stroke="st.color" stroke-width="1.9" />
    </template>
  </svg>
</template>
