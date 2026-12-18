<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'
import { apiPost, errorText } from '../lib/api'
import { formatDate, priorityLabel, projectColor, statusStyle } from '../lib/format'
import { isTopOverlay, popOverlay, pushOverlay } from '../lib/overlay'
import { navigate } from '../lib/router'
import {
  activeProjectId,
  activeWorkspaceName,
  ensureTasks,
  selectProject,
  tasksCache,
  workspaceProjects,
} from '../lib/store'
import { ui } from '../lib/ui'
import type { SearchHit, SearchResult } from '../lib/types'

interface ResultItem {
  key: string
  kind: 'project' | 'task' | 'memory'
  title: string
  subtitle: string
  icon: string
  accent?: string
  meta?: string
  action: () => void
}

interface ResultSection {
  title: string
  items: ResultItem[]
  loading?: boolean
  notice?: string
}

const inputRef = ref<HTMLInputElement | null>(null)
const q = ref('')
const selected = ref(0)
const tasksLoading = ref(false)
const memHits = ref<SearchHit[]>([])
const memSearching = ref(false)
const memNotice = ref('')
let overlayId: symbol | null = null
let memTimer: number | undefined
let memSeq = 0

function close() {
  ui.searchOpen = false
}

function onGlobalKeydown(e: KeyboardEvent) {
  if (e.key.toLowerCase() === 'k' && (e.metaKey || e.ctrlKey) && !e.altKey) {
    e.preventDefault()
    ui.searchOpen = !ui.searchOpen
    return
  }
  if (e.key === 'Escape' && ui.searchOpen && overlayId && isTopOverlay(overlayId)) {
    e.preventDefault()
    close()
  }
}

async function loadTasksForSearch() {
  const list = workspaceProjects.value
  if (!list.length) return
  tasksLoading.value = true
  try {
    await Promise.allSettled(list.map((p) => ensureTasks(p.id)))
  } finally {
    tasksLoading.value = false
  }
}

watch(
  () => ui.searchOpen,
  (open) => {
    if (open) {
      overlayId = pushOverlay()
      q.value = ''
      selected.value = 0
      memHits.value = []
      memNotice.value = ''
      memSearching.value = false
      nextTick(() => inputRef.value?.focus())
      void loadTasksForSearch()
    } else {
      if (overlayId) {
        popOverlay(overlayId)
        overlayId = null
      }
      if (memTimer) window.clearTimeout(memTimer)
    }
  },
)

watch(q, (value) => {
  selected.value = 0
  if (memTimer) window.clearTimeout(memTimer)
  memHits.value = []
  memNotice.value = ''
  memSearching.value = false
  const query = value.trim()
  if (!ui.searchOpen || query.length < 2) return
  if (!activeProjectId.value) {
    memNotice.value = 'Select a project to search its memories.'
    return
  }
  const projectId = activeProjectId.value
  memTimer = window.setTimeout(async () => {
    const seq = ++memSeq
    memSearching.value = true
    try {
      const res = await apiPost<SearchResult>(`/v1/projects/${encodeURIComponent(projectId)}/search`, {
        query,
        limit: 5,
        mode: 'lexical',
      })
      if (seq === memSeq) memHits.value = Array.isArray(res?.hits) ? res.hits : []
    } catch (err) {
      if (seq === memSeq) {
        memHits.value = []
        memNotice.value = errorText(err, 'Memory search failed')
      }
    } finally {
      if (seq === memSeq) memSearching.value = false
    }
  }, 260)
})

const queryLower = computed(() => q.value.trim().toLowerCase())

const projectItems = computed<ResultItem[]>(() => {
  const needle = queryLower.value
  let list = workspaceProjects.value.filter((p) => {
    if (!needle) return true
    return (
      p.name.toLowerCase().includes(needle) ||
      (p.description ?? '').toLowerCase().includes(needle) ||
      p.id.toLowerCase().includes(needle)
    )
  })
  if (!needle) list = [...list].sort((a, b) => b.updated_at.localeCompare(a.updated_at))
  return list.slice(0, 6).map((p) => ({
    key: 'project:' + p.id,
    kind: 'project',
    title: p.name,
    subtitle: p.description?.trim() || activeWorkspaceName.value,
    icon: 'folder',
    accent: projectColor(p.id),
    meta: 'Project',
    action: () => {
      selectProject(p.id)
      navigate('/tasks', { project: p.id })
    },
  }))
})

const taskItems = computed<ResultItem[]>(() => {
  const needle = queryLower.value
  const collected: Array<{ item: ResultItem; updatedAt: string }> = []
  for (const p of workspaceProjects.value) {
    const cache = tasksCache[p.id]
    if (!cache || cache.status !== 'ready') continue
    for (const t of cache.tasks) {
      const hay = `${t.title} ${t.description ?? ''} ${t.status} ${t.id}`.toLowerCase()
      if (needle && !hay.includes(needle)) continue
      const st = statusStyle(t.status)
      collected.push({
        updatedAt: t.updated_at,
        item: {
          key: 'task:' + t.id,
          kind: 'task',
          title: t.title,
          subtitle: `${p.name} · ${st.label}`,
          icon: 'tasks',
          accent: st.color,
          meta: [priorityLabel(t.priority), t.due_at ? formatDate(t.due_at) : ''].filter(Boolean).join(' · '),
          action: () => {
            navigate('/tasks', { project: p.id, task: t.id })
          },
        },
      })
    }
  }
  collected.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
  return collected.slice(0, needle ? 8 : 6).map((x) => x.item)
})

const memoryItems = computed<ResultItem[]>(() =>
  memHits.value.map((hit) => ({
    key: 'memory:' + hit.chunk_id,
    kind: 'memory',
    title: hit.memory_key,
    subtitle: (hit.snippet || hit.text || '').replace(/\s+/g, ' ').slice(0, 140),
    icon: 'memory',
    accent: '#9485f5',
    meta: `rev ${hit.revision_seq} · chunk ${hit.chunk_index + 1}`,
    action: () => {
      if (!activeProjectId.value) return
      navigate('/memory', { project: activeProjectId.value, memory: hit.memory_key })
    },
  })),
)

const showMemory = computed(() => queryLower.value.length >= 2)

const sections = computed<ResultSection[]>(() => {
  const out: ResultSection[] = []
  out.push({ title: 'Projects', items: projectItems.value })
  out.push({ title: 'Tasks', items: taskItems.value, loading: tasksLoading.value })
  if (showMemory.value) {
    out.push({
      title: 'Memory',
      items: memoryItems.value,
      loading: memSearching.value,
      notice: memNotice.value || undefined,
    })
  }
  // Keep the palette clean: only render sections that have content, are loading, or carry a notice.
  return out.filter((s) => s.items.length > 0 || s.loading || !!s.notice)
})

const flat = computed<ResultItem[]>(() => sections.value.flatMap((s) => s.items))

const anyResult = computed(() => flat.value.length > 0)
const anyLoading = computed(() => tasksLoading.value || memSearching.value)

watch(flat, (list) => {
  if (selected.value >= list.length) selected.value = Math.max(0, list.length - 1)
})

watch(selected, (idx) => {
  nextTick(() => {
    const el = document.querySelector<HTMLElement>(`[data-search-index="${idx}"]`)
    el?.scrollIntoView({ block: 'nearest' })
  })
})

function activate(item: ResultItem | undefined) {
  if (!item) return
  close()
  item.action()
}

function onInputKeydown(e: KeyboardEvent) {
  const list = flat.value
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (list.length) selected.value = (selected.value + 1) % list.length
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (list.length) selected.value = (selected.value - 1 + list.length) % list.length
  } else if (e.key === 'Enter') {
    e.preventDefault()
    activate(list[selected.value])
  }
}

onMounted(() => {
  window.addEventListener('keydown', onGlobalKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onGlobalKeydown)
  if (overlayId) popOverlay(overlayId)
  if (memTimer) window.clearTimeout(memTimer)
})
</script>

<template>
  <Teleport to="body">
    <div v-if="ui.searchOpen" class="fixed inset-0 z-[110]" role="dialog" aria-modal="true" aria-label="Global search">
      <div class="absolute inset-0 bg-black/65 backdrop-blur-[2px] animate-fade-in" @click="close"></div>
      <div class="relative mx-auto mt-[9vh] w-[calc(100%-2rem)] max-w-[660px] animate-pop-in">
        <div class="flex max-h-[74vh] flex-col overflow-hidden rounded-2xl border border-ink-600 bg-ink-800/95 shadow-[0_30px_80px_rgba(0,0,0,0.65)] backdrop-blur">
          <div class="flex items-center gap-2.5 border-b border-ink-700 px-4 py-3">
            <Icon name="search" :size="18" class="shrink-0 text-brand-400" />
            <input
              ref="inputRef"
              v-model="q"
              type="text"
              class="min-w-0 flex-1 bg-transparent text-sm text-mist-100 outline-none placeholder:text-mist-400/70"
              placeholder="Search tasks, projects, memories…"
              aria-label="Search query"
              autocomplete="off"
              spellcheck="false"
              @keydown="onInputKeydown"
            />
            <Spinner v-if="anyLoading" :size="15" class="text-mist-400" />
            <button
              type="button"
              class="rounded border border-ink-600 bg-ink-850 px-1.5 py-0.5 text-[10px] font-medium text-mist-400 hover:text-mist-200"
              aria-label="Close search"
              @click="close"
            >
              Esc
            </button>
          </div>

          <div class="min-h-0 flex-1 overflow-y-auto px-2 py-2">
            <template v-for="section in sections" :key="section.title">
              <div v-if="section.items.length || section.loading || section.notice" class="mb-1">
                <div class="flex items-center justify-between px-2.5 pt-2 pb-1">
                  <span class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">{{ section.title }}</span>
                  <span v-if="section.loading" class="text-[10px] text-mist-400">Searching…</span>
                </div>
                <p v-if="section.notice && !section.items.length" class="px-2.5 py-1.5 text-xs text-mist-400">
                  {{ section.notice }}
                </p>
                <div v-if="section.loading && !section.items.length" class="space-y-1 px-2">
                  <div class="skeleton h-8 w-full"></div>
                  <div class="skeleton h-8 w-3/4"></div>
                </div>
                <button
                  v-for="item in section.items"
                  :key="item.key"
                  type="button"
                  :data-search-index="flat.indexOf(item)"
                  class="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors"
                  :class="flat.indexOf(item) === selected ? 'bg-ink-750 ring-1 ring-brand-500/35' : 'hover:bg-ink-750/70'"
                  @mouseenter="selected = flat.indexOf(item)"
                  @click="activate(item)"
                >
                  <span
                    class="flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-ink-700 bg-ink-850"
                    :style="{ color: item.accent || '#aab2c5' }"
                  >
                    <Icon :name="item.icon" :size="14" />
                  </span>
                  <span class="min-w-0 flex-1">
                    <span class="block truncate text-[13px] font-medium text-mist-100">{{ item.title }}</span>
                    <span class="block truncate text-[11px] text-mist-400">{{ item.subtitle }}</span>
                  </span>
                  <span v-if="item.meta" class="hidden shrink-0 text-[11px] text-mist-400 sm:block">{{ item.meta }}</span>
                  <Icon name="chevronRight" :size="13" class="shrink-0 text-mist-400 opacity-60" />
                </button>
              </div>
            </template>

            <div
              v-if="queryLower && !anyResult && !anyLoading && !memNotice"
              class="flex flex-col items-center justify-center px-4 py-10 text-center"
            >
              <span class="mb-2 flex h-10 w-10 items-center justify-center rounded-xl border border-ink-700 bg-ink-850 text-mist-400">
                <Icon name="search" :size="18" />
              </span>
              <p class="text-sm font-medium text-mist-200">No results for “{{ q.trim() }}”</p>
              <p class="mt-1 text-xs text-mist-400">Try a task title, project name, status, or memory keyword.</p>
            </div>
            <div v-if="!queryLower && !anyResult && !anyLoading" class="px-4 py-8 text-center text-xs text-mist-400">
              No projects or tasks in {{ activeWorkspaceName }} yet.
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-ink-700 bg-ink-850/60 px-4 py-2 text-[11px] text-mist-400">
            <span class="flex items-center gap-1"><kbd class="rounded border border-ink-600 bg-ink-800 px-1">↑</kbd><kbd class="rounded border border-ink-600 bg-ink-800 px-1">↓</kbd> navigate</span>
            <span class="flex items-center gap-1"><kbd class="rounded border border-ink-600 bg-ink-800 px-1">↵</kbd> open</span>
            <span class="flex items-center gap-1"><kbd class="rounded border border-ink-600 bg-ink-800 px-1">esc</kbd> close</span>
            <span class="ml-auto hidden items-center gap-1 sm:flex">
              <Icon name="memory" :size="12" /> Memory results use lexical search in the active project
            </span>
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>
