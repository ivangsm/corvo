<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import { priorityInfo } from '../lib/format'

const props = withDefaults(
  defineProps<{
    value: number | null | undefined
    iconOnly?: boolean
    size?: number
  }>(),
  { size: 14 },
)

const info = computed(() => priorityInfo(props.value))
</script>

<template>
  <span
    class="inline-flex items-center gap-1.5 whitespace-nowrap text-xs font-medium"
    :style="{ color: info.color }"
    :title="`Priority: ${info.label}`"
  >
    <Icon name="flag" :size="size" :stroke-width="2" />
    <span v-if="!iconOnly">{{ info.label }}</span>
  </span>
</template>
