<script setup lang="ts">
import Icon from './Icon.vue'
import { useRoute } from '../lib/router'
import { goTo } from '../lib/nav'

const { route } = useRoute()

const items = [
  { path: '/home', icon: 'home', label: 'Home' },
  { path: '/tasks', icon: 'tasks', label: 'Tasks' },
  { path: '/memory', icon: 'memory', label: 'Memory' },
  { path: '/agents', icon: 'agent', label: 'Agents' },
  { path: '/queues', icon: 'queues', label: 'Queues' },
  { path: '/audit', icon: 'audit', label: 'Audit' },
  { path: '/settings', icon: 'settings', label: 'Settings' },
]
</script>

<template>
  <nav
    class="flex w-[52px] shrink-0 flex-col items-center gap-1 border-r border-ink-700/70 bg-[#101217] py-2.5"
    aria-label="Primary navigation"
  >
    <button
      v-for="item in items"
      :key="item.path"
      type="button"
      class="group relative flex h-10 w-10 items-center justify-center rounded-xl transition-colors"
      :class="
        route.path === item.path
          ? 'bg-brand-500/15 text-brand-400'
          : 'text-mist-400 hover:bg-ink-750 hover:text-mist-200'
      "
      :aria-label="item.label"
      :aria-current="route.path === item.path ? 'page' : undefined"
      @click="goTo(item.path)"
    >
      <span
        v-if="route.path === item.path"
        class="absolute top-1/2 -left-[5px] h-5 w-[3px] -translate-y-1/2 rounded-r-full bg-brand-500"
      ></span>
      <Icon :name="item.icon" :size="20" :stroke-width="route.path === item.path ? 2 : 1.8" />
      <span
        class="pointer-events-none absolute top-1/2 left-[calc(100%+10px)] z-[80] -translate-y-1/2 rounded-md border border-ink-600 bg-[#0b0d11] px-2 py-1 text-[11px] font-medium whitespace-nowrap text-mist-200 opacity-0 shadow-[0_8px_24px_rgba(0,0,0,0.5)] transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
        role="tooltip"
      >
        {{ item.label }}
      </span>
    </button>
  </nav>
</template>
