<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    name: string
    size?: number | string
    strokeWidth?: number | string
    class?: string
  }>(),
  { size: 18, strokeWidth: 1.8 },
)

const dot = (cx: number, cy: number, r = 1.2) =>
  `<circle cx="${cx}" cy="${cy}" r="${r}" fill="currentColor" stroke="none"/>`

const ICONS: Record<string, string> = {
  logo:
    '<rect x="1.5" y="1.5" width="21" height="21" rx="6" fill="#7b68ee" stroke="none"/><path d="M6.2 8.3c2.3.8 4.5 1 6 2.4 1.5-1.4 3.7-1.6 6-2.4-.8 2.3-1.7 3.9-3.9 5.4l.8 3.1L12 15.2l-3.1 1.6.8-3.1C7.5 12.2 6.6 10.6 6.2 8.3z" fill="#fff" stroke="none"/><circle cx="10.7" cy="10.7" r=".72" fill="#7b68ee" stroke="none"/>',
  home: '<path d="M3 10.5 12 3l9 7.5"/><path d="M5 9.5V20a1 1 0 0 0 1 1h4v-6h4v6h4a1 1 0 0 0 1-1V9.5"/>',
  tasks:
    '<rect x="3" y="4" width="6.5" height="6.5" rx="1.8"/><path d="m4.8 7.3 1.1 1.1 2-2"/><path d="M13 7.2h8"/><rect x="3" y="13.5" width="6.5" height="6.5" rx="1.8"/><path d="m4.8 16.8 1.1 1.1 2-2"/><path d="M13 16.8h8"/>',
  memory:
    '<path d="M12 5a3.5 3.5 0 0 0-3.5 3.5v.8A3.6 3.6 0 0 0 5.6 16v1.4A2.6 2.6 0 0 0 8.2 20H10a2 2 0 0 0 2-2V5z"/><path d="M12 5a3.5 3.5 0 0 1 3.5 3.5v.8a3.6 3.6 0 0 1 2.9 6.7v1.4a2.6 2.6 0 0 1-2.6 2.6H14a2 2 0 0 1-2-2"/>',
  agent:
    `<rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 4.5V8"/><circle cx="12" cy="3" r="1" fill="currentColor" stroke="none"/><path d="M2.5 13v2.5M21.5 13v2.5"/>${dot(9, 13, 1.1)}${dot(15, 13, 1.1)}<path d="M9.5 16.8h5"/>`,
  queues:
    '<path d="M4 13V5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5V13"/><path d="M4 13h4.2l1.8 2.8h4L15.8 13H20v5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18z"/>',
  audit: '<path d="M12 3 5 6v6c0 4.5 3 7.8 7 9 4-1.2 7-4.5 7-9V6z"/><path d="m9 12 2.1 2.1L15 10.2"/>',
  settings:
    '<circle cx="12" cy="12" r="3"/><path d="M19.4 14.6a1.7 1.7 0 0 0 .3 1.9l.2.2a2 2 0 1 1-2.8 2.8l-.2-.2a1.7 1.7 0 0 0-1.9-.3 1.7 1.7 0 0 0-1 1.5v.3a2 2 0 1 1-4 0v-.2a1.7 1.7 0 0 0-1-1.6 1.7 1.7 0 0 0-1.9.3l-.2.2a2 2 0 1 1-2.8-2.8l.2-.2a1.7 1.7 0 0 0 .3-1.9 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.2a1.7 1.7 0 0 0 1.6-1 1.7 1.7 0 0 0-.3-1.9l-.2-.2a2 2 0 1 1 2.8-2.8l.2.2a1.7 1.7 0 0 0 1.9.3h.1a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.2a1.7 1.7 0 0 0 1 1.6 1.7 1.7 0 0 0 1.9-.3l.2-.2a2 2 0 1 1 2.8 2.8l-.2.2a1.7 1.7 0 0 0-.3 1.9v.1a1.7 1.7 0 0 0 1.5 1h.3a2 2 0 1 1 0 4h-.2a1.7 1.7 0 0 0-1.6 1z"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.6-3.6"/>',
  chevronDown: '<path d="m6 9 6 6 6-6"/>',
  chevronRight: '<path d="m9 6 6 6-6 6"/>',
  chevronLeft: '<path d="m15 6-6 6 6 6"/>',
  arrowLeft: '<path d="M19 12H5"/><path d="m11 18-6-6 6-6"/>',
  arrowRight: '<path d="M5 12h14"/><path d="m13 6 6 6-6 6"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  x: '<path d="M6 6l12 12M18 6 6 18"/>',
  star: '<path d="m12 3.2 2.8 5.6 6.2.9-4.5 4.4 1.1 6.2L12 17.4l-5.6 2.9 1.1-6.2L3 9.7l6.2-.9z"/>',
  starFilled:
    '<path d="m12 3.2 2.8 5.6 6.2.9-4.5 4.4 1.1 6.2L12 17.4l-5.6 2.9 1.1-6.2L3 9.7l6.2-.9z" fill="currentColor"/>',
  list: `<path d="M8.5 6h12M8.5 12h12M8.5 18h12"/>${dot(3.8, 6, 1.1)}${dot(3.8, 12, 1.1)}${dot(3.8, 18, 1.1)}`,
  board:
    '<rect x="3" y="4" width="5.2" height="16" rx="1.6"/><rect x="9.8" y="4" width="5.2" height="11" rx="1.6"/><rect x="16.6" y="4" width="4.4" height="7.5" rx="1.6"/>',
  gripVertical: `${dot(9, 6)}${dot(15, 6)}${dot(9, 12)}${dot(15, 12)}${dot(9, 18)}${dot(15, 18)}`,
  calendar: '<rect x="3" y="5" width="18" height="16" rx="2.2"/><path d="M16 3v4M8 3v4M3 10h18"/>',
  flag: '<path d="M5.5 21V4"/><path d="M5.5 4.5h12l-2.2 4 2.2 4h-12"/>',
  user: '<circle cx="12" cy="8" r="4"/><path d="M4.5 20.5c1.4-3.7 4.2-5.5 7.5-5.5s6.1 1.8 7.5 5.5"/>',
  users:
    '<circle cx="9" cy="8.5" r="3.5"/><path d="M2.5 20c1.2-3.3 3.6-5 6.5-5s5.3 1.7 6.5 5"/><path d="M16 5.2a3.3 3.3 0 0 1 0 6.4M18.5 15.3c1.5.7 2.6 2.1 3.2 4.2"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5.2l3.2 2"/>',
  timer: '<circle cx="12" cy="13.5" r="7.5"/><path d="M12 9.8v3.7l2.4 1.7M9.5 2.5h5M12 2.5V6"/>',
  play: '<path d="M7.5 5v14l11-7z"/>',
  refresh:
    '<path d="M20 11.5a8 8 0 0 0-14.6-3.4M4 4v4.5h4.5"/><path d="M4 12.5a8 8 0 0 0 14.6 3.4M20 20v-4.5h-4.5"/>',
  trash: '<path d="M4 7h16M9 7V4.2h6V7M6.2 7l1 13h9.6l1-13M10 11v5.5M14 11v5.5"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5.5A1.5 1.5 0 0 1 6.5 4H16"/>',
  check: '<path d="m5 12.5 4.8 4.8L19.5 6.5"/>',
  alertTriangle: '<path d="M12 3.2 2.6 20h18.8z"/><path d="M12 9.5V14M12 17.2h.01"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5.2M12 7.8h.01"/>',
  logout:
    '<path d="M14.5 4H19a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1h-4.5"/><path d="m9.5 8-4 4 4 4M6 12h10.5"/>',
  eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/>',
  eyeOff:
    '<path d="m3 3 18 18"/><path d="M10.6 5.1A10.7 10.7 0 0 1 12 5c6.5 0 10 7 10 7a17.6 17.6 0 0 1-3.1 4.1M6.7 6.8A17.4 17.4 0 0 0 2 12s3.5 7 10 7c1.7 0 3.2-.4 4.5-1.1"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',
  folder: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  key: '<circle cx="8" cy="15" r="4"/><path d="m11 12 9-9M17 6l3 3M14 9l2 2"/>',
  sparkles:
    '<path d="m12 3 1.8 4.7L18.5 9.5l-4.7 1.8L12 16l-1.8-4.7L5.5 9.5l4.7-1.8z"/><path d="m19 15 .8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z"/>',
  archive:
    '<rect x="3" y="4" width="18" height="4.2" rx="1.2"/><path d="M5 8.2V19a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V8.2M10 12.2h4"/>',
  restore: '<path d="M3 12a9 9 0 1 0 2.8-6.5L3 8"/><path d="M3 3.5V8h4.5"/>',
  hash: '<path d="M5 9h14M4 15h14M10 3.5 8.2 20.5M15.8 3.5 14 20.5"/>',
  building:
    '<rect x="4" y="3" width="10" height="18" rx="1.2"/><path d="M14 9h6v12h-6M8 7h2M8 11h2M8 15h2M17 13h.01M17 17h.01"/>',
  mail: '<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3.5 7.5 8.5 5.7 8.5-5.7"/>',
  dots: `${dot(5, 12, 1.5)}${dot(12, 12, 1.5)}${dot(19, 12, 1.5)}`,
  send: '<path d="M21.5 2.5 10.8 13.2"/><path d="M21.5 2.5 15 21.5l-4.2-8.3-8.3-4.2z"/>',
  collapseAll: '<path d="m7 4.5 5 5 5-5M7 19.5l5-5 5 5"/>',
  expandAll: '<path d="m7 9.5 5-5 5 5M7 14.5l5 5 5-5"/>',
  filter: '<path d="M3.5 5h17l-6.6 7.8V19l-3.8 1.8v-8z"/>',
  link: '<path d="M10 13.5a4.5 4.5 0 0 0 6.4 0l2-2a4.5 4.5 0 0 0-6.4-6.4l-1 1"/><path d="M14 10.5a4.5 4.5 0 0 0-6.4 0l-2 2a4.5 4.5 0 0 0 6.4 6.4l1-1"/>',
  archiveBox:
    '<path d="M4 7.5 12 3l8 4.5v9L12 21l-8-4.5z"/><path d="M4 7.5 12 12l8-4.5M12 12v9"/>',
  bolt: '<path d="M13 2.5 4.5 14H11l-1 7.5L18.5 10H12z"/>',
  layers: '<path d="m12 3 9 5-9 5-9-5z"/><path d="m3 12.5 9 5 9-5"/><path d="m3 16.5 9 5 9-5"/>',
  circle: '<circle cx="12" cy="12" r="8"/>',
  edit: '<path d="M4 20h4l10.5-10.5a2.1 2.1 0 0 0-3-3L5 17z"/><path d="m13.5 6.5 4 4"/>',
  alignLeft: '<path d="M4 6h16M4 12h12M4 18h14"/>',
  history: '<path d="M3 12a9 9 0 1 0 2.8-6.5L3 8"/><path d="M3 3.5V8h4.5M12 7.5V12l3 1.8"/>',
  inbox:
    '<path d="M4 13V5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5V13"/><path d="M4 13h4.2l1.8 2.8h4L15.8 13H20v5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18z"/>',
}

const markup = computed(() => ICONS[props.name] ?? ICONS['info'])
const px = computed(() => (typeof props.size === 'number' ? `${props.size}px` : props.size))
</script>

<template>
  <svg
    :width="px"
    :height="px"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    :stroke-width="strokeWidth"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
    class="shrink-0"
    v-html="markup"
  />
</template>
