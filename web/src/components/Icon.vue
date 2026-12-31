<script setup lang="ts">
import { computed } from 'vue'
import {
  House, ListTodo, Brain, Bot, Inbox, ShieldCheck, Settings, Search,
  ChevronDown, ChevronRight, ChevronLeft, ArrowLeft, ArrowRight, Plus, X, Star,
  List, Columns3, GripVertical, Calendar, Flag, UserRound, UsersRound, Clock,
  Timer, Play, RefreshCw, Trash2, Copy, Check, TriangleAlert, Info, LogOut,
  Eye, EyeOff, Folder, KeyRound, Sparkles, Archive, ArchiveRestore, Hash,
  Building2, Mail, MoreHorizontal, Send, ChevronsDownUp, ChevronsUpDown,
  Filter, Link, Box, Zap, Layers, Circle, Pencil, AlignLeft, History,
} from '@lucide/vue'
import logoUrl from '../assets/corvo-mark.svg'

const props = withDefaults(
  defineProps<{
    name: string
    size?: number | string
    strokeWidth?: number | string
    class?: string
  }>(),
  { size: 18, strokeWidth: 1.8 },
)

// Keep the app's semantic names in one place while sharing a consistent icon family.
const icons: Record<string, typeof House> = {
  home: House, tasks: ListTodo, memory: Brain, agent: Bot, queues: Inbox,
  audit: ShieldCheck, settings: Settings, search: Search, chevronDown: ChevronDown,
  chevronRight: ChevronRight, chevronLeft: ChevronLeft, arrowLeft: ArrowLeft,
  arrowRight: ArrowRight, plus: Plus, x: X, star: Star, starFilled: Star,
  list: List, board: Columns3, gripVertical: GripVertical, calendar: Calendar,
  flag: Flag, user: UserRound, users: UsersRound, clock: Clock, timer: Timer,
  play: Play, refresh: RefreshCw, trash: Trash2, copy: Copy, check: Check,
  alertTriangle: TriangleAlert, info: Info, logout: LogOut, eye: Eye, eyeOff: EyeOff,
  folder: Folder, key: KeyRound, sparkles: Sparkles, archive: Archive,
  restore: ArchiveRestore, hash: Hash, building: Building2, mail: Mail,
  dots: MoreHorizontal, send: Send, collapseAll: ChevronsDownUp,
  expandAll: ChevronsUpDown, filter: Filter, link: Link, archiveBox: Box,
  bolt: Zap, layers: Layers, circle: Circle, edit: Pencil, alignLeft: AlignLeft,
  history: History, inbox: Inbox, shield: ShieldCheck,
}

const icon = computed(() => icons[props.name] ?? Info)
const px = computed(() => typeof props.size === 'number' ? `${props.size}px` : props.size)
</script>

<template>
  <img
    v-if="name === 'logo'"
    :src="logoUrl"
    :width="px"
    :height="px"
    :style="{ width: px, height: px }"
    :class="['shrink-0', props.class]"
    alt=""
    aria-hidden="true"
  />
  <component
    :is="icon"
    v-else
    :size="size"
    :stroke-width="strokeWidth"
    :fill="name === 'starFilled' ? 'currentColor' : 'none'"
    :class="['shrink-0', props.class]"
    aria-hidden="true"
    focusable="false"
  />
</template>
