<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import Modal from '../components/Modal.vue'
import PaginationStatus from '../components/PaginationStatus.vue'
import ProjectSelect from '../components/ProjectSelect.vue'
import SideDrawer from '../components/SideDrawer.vue'
import Spinner from '../components/Spinner.vue'
import { apiGet, apiPost, errorDetail, errorText } from '../lib/api'
import { formatDateTime, relativeTime, shortHash } from '../lib/format'
import { appendPage, DEFAULT_PAGE_SIZE, nextPageOffset, normalizeListPage } from '../lib/pagination'
import { setQuery, useRoute } from '../lib/router'
import {
  activeProject,
  activeProjectId,
  principalName,
  refreshProject,
} from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import type {
  IndexResult,
  ListPage,
  MemoryEntry,
  MemoryListResponse,
  MemoryManifestEntry,
  MemoryRevision,
  SearchHit,
  SearchResult,
} from '../lib/types'

const { route } = useRoute()
const enc = encodeURIComponent
const project = computed(() => activeProject.value)

/* ------------------------------ Manifest ------------------------------ */

const manifest = ref<MemoryManifestEntry[]>([])
const manifestLoading = ref(false)
const manifestLoadingMore = ref(false)
const manifestError = ref('')
const manifestMoreError = ref('')
const manifestPage = ref<ListPage | null>(null)
const manifestFilter = ref('')
const manifestTruncated = computed(() => manifestPage.value?.truncated === true)
const manifestHasMore = computed(() => nextPageOffset(manifestPage.value) !== undefined)
let manifestSeq = 0

const filteredManifest = computed(() => {
  const needle = manifestFilter.value.trim().toLowerCase()
  if (!needle) return manifest.value
  return manifest.value.filter(
    (m) => m.key.toLowerCase().includes(needle) || m.digest.toLowerCase().includes(needle),
  )
})

function resetManifestPagination() {
  manifestSeq += 1
  manifestPage.value = null
  manifestLoadingMore.value = false
  manifestMoreError.value = ''
}

async function loadManifest(pid: string, opts: { append?: boolean } = {}) {
  if (opts.append) {
    if (manifestLoading.value || manifestLoadingMore.value) return
    const offset = nextPageOffset(manifestPage.value)
    if (offset === undefined) return
    const seq = manifestSeq
    manifestLoadingMore.value = true
    manifestMoreError.value = ''
    try {
      const res = await apiGet<MemoryListResponse>(`/v1/projects/${enc(pid)}/memories`, {
        limit: DEFAULT_PAGE_SIZE,
        offset,
      })
      if (seq !== manifestSeq || pid !== activeProjectId.value) return
      const items = Array.isArray(res?.memories) ? res.memories : []
      manifest.value = appendPage(manifest.value, items, (m) => m.id)
      manifestPage.value = normalizeListPage(res)
      manifestError.value = ''
    } catch (err) {
      if (seq !== manifestSeq || pid !== activeProjectId.value) return
      manifestMoreError.value = errorText(err, 'Could not load more memories')
    } finally {
      if (seq === manifestSeq && pid === activeProjectId.value) manifestLoadingMore.value = false
    }
    return
  }
  const seq = ++manifestSeq
  manifestLoading.value = true
  manifestLoadingMore.value = false
  manifestError.value = ''
  manifestMoreError.value = ''
  manifestPage.value = null
  try {
    const res = await apiGet<MemoryListResponse>(`/v1/projects/${enc(pid)}/memories`, {
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
    })
    if (seq !== manifestSeq || pid !== activeProjectId.value) return
    manifest.value = Array.isArray(res?.memories) ? res.memories : []
    manifestPage.value = normalizeListPage(res)
  } catch (err) {
    if (seq !== manifestSeq || pid !== activeProjectId.value) return
    manifestError.value = errorText(err, 'Could not load memories')
  } finally {
    if (seq === manifestSeq && pid === activeProjectId.value) manifestLoading.value = false
  }
}

function reloadManifest() {
  if (activeProjectId.value) void loadManifest(activeProjectId.value)
}

function loadMoreManifest() {
  if (activeProjectId.value) void loadManifest(activeProjectId.value, { append: true })
}

/* ------------------------------- Search ------------------------------- */

const searchQuery = ref('')
const searchLoading = ref(false)
const searchDone = ref(false)
const searchError = ref('')
const searchResult = ref<SearchResult | null>(null)
const searchHitCount = computed(() => searchResult.value?.hits?.length ?? 0)

async function runSearch() {
  const pid = activeProjectId.value
  const query = searchQuery.value.trim()
  if (!pid) return
  if (!query) {
    searchError.value = 'Enter a query to search project memory.'
    return
  }
  searchLoading.value = true
  searchError.value = ''
  try {
    const res = await apiPost<SearchResult>(`/v1/projects/${enc(pid)}/search`, {
      query,
      limit: 20,
      mode: 'lexical',
    })
    searchResult.value = { hits: Array.isArray(res?.hits) ? res.hits : [], mode: res?.mode ?? 'lexical', degraded: !!res?.degraded, warnings: res?.warnings }
    searchDone.value = true
  } catch (err) {
    searchError.value = errorText(err, 'Search failed')
    searchDone.value = false
    searchResult.value = null
  } finally {
    searchLoading.value = false
  }
}

function clearSearch() {
  searchQuery.value = ''
  searchResult.value = null
  searchDone.value = false
  searchError.value = ''
}

function hitCitation(hit: SearchHit): string {
  return `${hit.memory_key} · rev ${hit.revision_seq} · chunk ${hit.chunk_index + 1} · ${shortHash(hit.revision_hash, 8, 4)}`
}

/* ---------------------------- Create memory --------------------------- */

const createOpen = ref(false)
const createKey = ref('')
const createContent = ref('')
const createRationale = ref('')
const createDigest = ref('')
const createError = ref('')
const createPending = ref(false)
const createKeyRef = ref<HTMLInputElement | null>(null)

function openCreate() {
  createKey.value = ''
  createContent.value = ''
  createRationale.value = ''
  createDigest.value = ''
  createError.value = ''
  createPending.value = false
  createOpen.value = true
  nextTick(() => createKeyRef.value?.focus())
}

function closeCreate() {
  if (createPending.value) return
  createOpen.value = false
}

async function submitCreate() {
  const pid = activeProjectId.value
  if (!pid || createPending.value) return
  if (!createKey.value.trim()) {
    createError.value = 'Key is required.'
    createKeyRef.value?.focus()
    return
  }
  if (!createContent.value.trim()) {
    createError.value = 'Content is required.'
    return
  }
  if (!createRationale.value.trim()) {
    createError.value = 'Rationale is required.'
    return
  }
  createPending.value = true
  createError.value = ''
  const key = createKey.value.trim()
  const body: Record<string, unknown> = {
    key,
    content: createContent.value,
    rationale: createRationale.value.trim(),
  }
  if (createDigest.value.trim()) body['digest'] = createDigest.value.trim()
  try {
    const result = await apiPost<{ memory?: MemoryEntry; revision?: MemoryRevision; created?: boolean }>(
      `/v1/projects/${enc(pid)}/memories`,
      body,
    )
    createOpen.value = false
    const rev = result?.revision?.seq ?? result?.memory?.revision
    toastSuccess(result?.created === false ? 'Memory updated' : 'Memory created', rev ? `${key} · rev ${rev}` : key)
    void refreshProject(pid)
    if (searchDone.value) void runSearch()
    await loadManifest(pid)
    if (selectedKey.value === key) void loadDetail(pid, key)
    else openMemory(key)
  } catch (err) {
    createError.value = errorText(err, 'Could not store memory')
    toastError(createError.value, errorDetail(err))
  } finally {
    createPending.value = false
  }
}

/* -------------------------------- Drawer ------------------------------- */

const selectedKey = computed(() => route.query.memory || null)
const drawerOpen = computed(() => !!selectedKey.value)

const entry = ref<MemoryEntry | null>(null)
const revisions = ref<MemoryRevision[]>([])
const detailLoading = ref(false)
const detailError = ref('')
const historyError = ref('')
const actionError = ref('')
const actionPending = ref<string | null>(null)
const archiveOpen = ref(false)
const archiveReason = ref('')
let detailSeq = 0

const sortedRevisions = computed(() => [...revisions.value].sort((a, b) => b.seq - a.seq))
const canRestore = computed(() => !!entry.value?.archived)

function openMemory(key: string) {
  setQuery({ memory: key })
}

function closeMemory() {
  setQuery({ memory: undefined })
}

async function loadDetail(pid: string, key: string) {
  const seq = ++detailSeq
  detailLoading.value = true
  detailError.value = ''
  historyError.value = ''
  actionError.value = ''
  archiveOpen.value = false
  archiveReason.value = ''
  const [entryRes, historyRes] = await Promise.allSettled([
    apiGet<MemoryEntry>(`/v1/projects/${enc(pid)}/memories/by-key`, { key }),
    apiGet<{ revisions?: MemoryRevision[] }>(`/v1/projects/${enc(pid)}/memories/history`, { key }),
  ])
  if (seq !== detailSeq) return
  if (entryRes.status === 'fulfilled') {
    entry.value = entryRes.value
  } else {
    entry.value = null
    detailError.value = errorText(entryRes.reason, 'Could not load memory')
  }
  if (historyRes.status === 'fulfilled') {
    revisions.value = Array.isArray(historyRes.value?.revisions) ? historyRes.value.revisions : []
  } else {
    revisions.value = []
    historyError.value = errorText(historyRes.reason, 'Could not load revision history')
  }
  detailLoading.value = false
}

watch(
  activeProjectId,
  (pid, prev) => {
    if (prev !== undefined) {
      // Reset project-scoped state when switching projects.
      manifest.value = []
      manifestLoading.value = false
      manifestError.value = ''
      resetManifestPagination()
      clearSearch()
      manifestFilter.value = ''
      if (selectedKey.value) setQuery({ memory: undefined }, { replace: true })
    }
    if (pid) void loadManifest(pid)
  },
  { immediate: true },
)

watch(
  selectedKey,
  (key) => {
    const pid = activeProjectId.value
    if (key && pid) {
      void loadDetail(pid, key)
    } else if (!key) {
      entry.value = null
      revisions.value = []
      detailLoading.value = false
      detailError.value = ''
      historyError.value = ''
      actionError.value = ''
      archiveOpen.value = false
      archiveReason.value = ''
    }
  },
  { immediate: true },
)

async function doAction(name: string, fn: () => Promise<void>) {
  if (actionPending.value) return
  actionPending.value = name
  actionError.value = ''
  try {
    await fn()
  } catch (err) {
    actionError.value = errorText(err, 'Action failed')
    toastError(actionError.value, errorDetail(err))
  } finally {
    actionPending.value = null
  }
}

function indexMemory() {
  const pid = activeProjectId.value
  const key = entry.value?.key
  if (!pid || !key) return
  void doAction('index', async () => {
    const res = await apiPost<IndexResult>(`/v1/projects/${enc(pid)}/memories/index`, { key })
    const chunks = Array.isArray(res?.chunks) ? res.chunks.length : 0
    toastSuccess(
      'Memory indexed',
      `rev ${res.revision_seq} · ${chunks} chunk${chunks === 1 ? '' : 's'} · embedded ${res.embedded ?? 0}, failed ${res.failed ?? 0}${res.degraded ? ' · degraded' : ''}`,
    )
  })
}

function startArchive() {
  archiveOpen.value = true
  archiveReason.value = ''
  nextTick(() => {
    const el = document.getElementById('memory-archive-reason') as HTMLInputElement | null
    el?.focus()
  })
}

function cancelArchive() {
  if (actionPending.value) return
  archiveOpen.value = false
  archiveReason.value = ''
}

function confirmArchive() {
  const pid = activeProjectId.value
  const key = entry.value?.key
  if (!pid || !key) return
  const reason = archiveReason.value.trim()
  if (!reason) {
    actionError.value = 'A reason is required to archive a memory.'
    return
  }
  void doAction('archive', async () => {
    const updated = await apiPost<MemoryEntry>(`/v1/projects/${enc(pid)}/memories/archive`, { key, reason })
    entry.value = updated ?? { ...entry.value!, archived: true }
    archiveOpen.value = false
    archiveReason.value = ''
    toastSuccess('Memory archived', key)
    await loadManifest(pid)
    if (searchDone.value) void runSearch()
  })
}

function restoreMemory() {
  const pid = activeProjectId.value
  const key = entry.value?.key
  if (!pid || !key) return
  void doAction('restore', async () => {
    const updated = await apiPost<MemoryEntry>(`/v1/projects/${enc(pid)}/memories/restore`, { key })
    entry.value = updated ?? { ...entry.value!, archived: false }
    toastSuccess('Memory restored', key)
    await loadManifest(pid)
    if (searchDone.value) void runSearch()
  })
}

function retryDetail() {
  if (activeProjectId.value && selectedKey.value) void loadDetail(activeProjectId.value, selectedKey.value)
}

function variantClass(key: string): string {
  // Stable soft tint derived from the key so list rows are easy to scan.
  let hash = 0
  for (let i = 0; i < key.length; i++) hash = (hash * 33 + key.charCodeAt(i)) >>> 0
  return ['text-brand-400', 'text-sky-400', 'text-emerald-400', 'text-amber-400', 'text-pink-400', 'text-teal-300'][hash % 6]
}
</script>

<template>
  <div class="flex h-full flex-col">
    <!-- Header -->
    <header class="shrink-0 border-b border-ink-700/70 bg-ink-900/60 px-5 pt-3 pb-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-xs text-mist-400">{{ project ? project.name : 'Select a project' }}</p>
          <h1 class="mt-0.5 flex items-center gap-2 text-xl font-bold tracking-tight text-mist-100">
            <Icon name="memory" :size="20" class="text-brand-400" /> Memory
          </h1>
          <p class="mt-1 text-[13px] text-mist-400">
            Versioned, citable facts and decisions for this project.
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <ProjectSelect aria-label="Select project for memory" placeholder="Select a project…" />
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="!activeProjectId || manifestLoading"
            title="Reload manifest"
            @click="reloadManifest"
          >
            <Spinner v-if="manifestLoading" :size="13" />
            <Icon v-else name="refresh" :size="14" />
            Reload
          </button>
          <button type="button" class="btn btn-primary btn-sm" :disabled="!activeProjectId" @click="openCreate">
            <Icon name="plus" :size="14" /> New Memory
          </button>
        </div>
      </div>
    </header>

    <!-- Body -->
    <div class="min-h-0 flex-1 overflow-y-auto">
      <!-- No project -->
      <div v-if="!activeProjectId" class="p-5">
        <EmptyState
          icon="memory"
          title="Choose a project to open its memory"
          description="Memories are scoped per project. Select a project above; if this workspace has no projects yet, create one from the sidebar."
        />
      </div>

      <div v-else class="mx-auto max-w-6xl px-5 py-4">
        <!-- Search panel -->
        <section class="card p-4">
          <form class="flex flex-wrap items-center gap-2" @submit.prevent="runSearch">
            <div class="relative min-w-[200px] flex-1">
              <span class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-mist-400">
                <Icon name="search" :size="15" />
              </span>
              <input
                v-model="searchQuery"
                type="text"
                class="input pr-9 pl-9"
                placeholder="Search project memory with lexical retrieval…"
                aria-label="Search memory"
                autocomplete="off"
              />
              <button
                v-if="searchQuery"
                type="button"
                class="absolute top-1/2 right-2 inline-flex h-6 w-6 -translate-y-1/2 items-center justify-center rounded text-mist-400 hover:bg-ink-700 hover:text-mist-100"
                aria-label="Clear query"
                @click="clearSearch"
              >
                <Icon name="x" :size="13" />
              </button>
            </div>
            <span class="chip bg-ink-700/70 text-mist-400 ring-1 ring-ink-600" title="Search mode sent to POST /search">mode: lexical</span>
            <button type="submit" class="btn btn-primary btn-sm" :disabled="searchLoading">
              <Spinner v-if="searchLoading" :size="13" />
              <Icon v-else name="search" :size="14" />
              Search
            </button>
            <button v-if="searchDone || searchError" type="button" class="btn btn-ghost btn-sm" @click="clearSearch">
              Clear results
            </button>
          </form>

          <p v-if="searchError" class="mt-2.5 rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
            {{ searchError }}
          </p>
        </section>

        <!-- Search results -->
        <section v-if="searchDone || searchLoading" class="mt-4">
          <div class="mb-2 flex flex-wrap items-center gap-2">
            <h2 class="text-sm font-semibold text-mist-100">
              Search results
              <span v-if="searchResult" class="ml-1 font-normal text-mist-400">for “{{ searchQuery.trim() }}”</span>
            </h2>
            <span v-if="searchResult" class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ searchHitCount }} hit{{ searchHitCount === 1 ? '' : 's' }}</span>
            <span v-if="searchResult?.degraded" class="chip bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30">degraded</span>
          </div>

          <div v-if="searchLoading" class="space-y-2">
            <div v-for="n in 3" :key="n" class="skeleton h-24 rounded-xl"></div>
          </div>

          <template v-else-if="searchResult">
            <div
              v-if="searchResult.warnings && searchResult.warnings.length"
              class="mb-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200"
            >
              <p v-for="(w, i) in searchResult.warnings" :key="i">{{ w }}</p>
            </div>

            <EmptyState
              v-if="searchHitCount === 0"
              icon="search"
              title="No memory matches"
              description="No indexed memory matched this query. Try a different term, or index a memory revision from its detail panel."
              compact
            />

            <ul v-else class="space-y-2.5">
              <li v-for="hit in searchResult.hits" :key="hit.chunk_id" class="card p-4">
                <div class="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-mono text-[13px] font-semibold text-brand-400 hover:underline"
                    :title="`Open memory ${hit.memory_key}`"
                    @click="openMemory(hit.memory_key)"
                  >
                    <Icon name="memory" :size="14" /> {{ hit.memory_key }}
                  </button>
                  <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">rev {{ hit.revision_seq }}</span>
                  <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">chunk {{ hit.chunk_index + 1 }}</span>
                  <span class="ml-auto text-[11px] text-mist-400 tabular-nums">score {{ hit.score.toFixed(3) }}</span>
                </div>
                <p class="mt-2.5 text-[13px] leading-relaxed whitespace-pre-wrap break-words text-mist-200">{{ hit.snippet || hit.text }}</p>
                <div class="mt-3 flex flex-wrap items-center gap-2 border-t border-ink-700/70 pt-2.5 text-[11px] text-mist-400">
                  <Icon name="link" :size="12" class="shrink-0" />
                  <span class="font-medium text-mist-400">Citation</span>
                  <code class="rounded bg-ink-900 px-1.5 py-0.5 font-mono text-[11px] break-all text-mist-300">{{ hitCitation(hit) }}</code>
                  <button type="button" class="ml-auto inline-flex items-center gap-1 text-brand-400 hover:underline" @click="openMemory(hit.memory_key)">
                    Open memory <Icon name="chevronRight" :size="12" />
                  </button>
                </div>
              </li>
            </ul>
          </template>
        </section>

        <!-- Manifest -->
        <section class="mt-5">
          <div class="mb-2 flex flex-wrap items-center gap-2">
            <h2 class="text-sm font-semibold text-mist-100">Manifest</h2>
            <span
              class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600"
              :title="manifestTruncated ? 'Loaded page is truncated; more memories exist' : undefined"
            >
              {{ manifest.length }}{{ manifestTruncated ? '+' : '' }} active
            </span>
            <div class="relative ml-auto w-[200px] max-w-full">
              <span class="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-mist-400">
                <Icon name="filter" :size="13" />
              </span>
              <input
                v-model="manifestFilter"
                type="text"
                class="input input-sm pr-2 pl-7"
                placeholder="Filter manifest by key…"
                aria-label="Filter manifest by key"
              />
            </div>
          </div>

          <div v-if="manifestLoading && manifest.length === 0" class="space-y-2" aria-busy="true">
            <div v-for="n in 4" :key="n" class="skeleton h-14 rounded-xl"></div>
          </div>
          <ErrorBanner v-else-if="manifestError" :message="`Could not load memories: ${manifestError}`" show-retry @retry="reloadManifest" />

          <EmptyState
            v-else-if="manifest.length === 0"
            icon="memory"
            title="No memories in this project yet"
            description="Store a decision, fact or convention with a rationale so teammates and agents can retrieve and cite it."
          >
            <button type="button" class="btn btn-primary btn-sm" @click="openCreate">
              <Icon name="plus" :size="14" /> New Memory
            </button>
          </EmptyState>

          <EmptyState
            v-else-if="filteredManifest.length === 0"
            icon="filter"
            title="No keys match your filter"
            description="Clear the manifest filter to see all memories."
            compact
          >
            <button type="button" class="btn btn-secondary btn-sm" @click="manifestFilter = ''">Clear filter</button>
          </EmptyState>

          <ul v-else class="space-y-1.5">
            <li v-for="m in filteredManifest" :key="m.id">
              <div class="card flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2.5 transition-colors hover:border-ink-600">
                <button
                  type="button"
                  class="flex min-w-0 flex-1 items-center gap-2 text-left"
                  :title="`View memory ${m.key}`"
                  @click="openMemory(m.key)"
                >
                  <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-ink-700 bg-ink-900" :class="variantClass(m.key)">
                    <Icon name="memory" :size="14" />
                  </span>
                  <span class="min-w-0">
                    <span class="block truncate font-mono text-[13px] font-semibold text-mist-100">{{ m.key }}</span>
                    <span class="block truncate text-[11px] text-mist-400">
                      digest {{ shortHash(m.digest, 12, 4) }} · head {{ shortHash(m.head_hash, 8, 4) }} · updated {{ relativeTime(m.updated_at) }}
                    </span>
                  </span>
                </button>
                <span class="chip shrink-0 bg-brand-500/15 text-brand-400 ring-1 ring-brand-500/30">v{{ m.revision }}</span>
                <button type="button" class="btn btn-secondary btn-sm" @click="openMemory(m.key)">
                  View
                </button>
              </div>
            </li>
          </ul>

          <PaginationStatus
            :loaded="manifest.length"
            label="active memories"
            :truncated="manifestTruncated"
            :has-more="manifestHasMore"
            :loading-more="manifestLoadingMore"
            :error="manifestMoreError"
            @load-more="loadMoreManifest"
          />
        </section>
      </div>
    </div>

    <!-- Create memory modal -->
    <Modal
      :open="createOpen"
      title="New memory"
      :subtitle="project ? `Stored in ${project.name}` : ''"
      max-width="max-w-xl"
      :closeable="!createPending"
      @close="closeCreate"
    >
      <form id="create-memory-form" class="space-y-3.5" @submit.prevent="submitCreate">
        <div>
          <label for="memory-key" class="label">Key</label>
          <input
            id="memory-key"
            ref="createKeyRef"
            v-model="createKey"
            type="text"
            class="input font-mono"
            placeholder="e.g. architecture.db-migrations"
            autocomplete="off"
            spellcheck="false"
            :disabled="createPending"
          />
          <p class="mt-1 text-[11px] text-mist-400">Unique per project. Reusing an existing key creates a new revision.</p>
        </div>
        <div>
          <label for="memory-content" class="label">Content</label>
          <textarea
            id="memory-content"
            v-model="createContent"
            class="input min-h-[120px] resize-y"
            rows="5"
            placeholder="The canonical fact, decision or convention…"
            :disabled="createPending"
          ></textarea>
        </div>
        <div>
          <label for="memory-rationale" class="label">Rationale</label>
          <textarea
            id="memory-rationale"
            v-model="createRationale"
            class="input min-h-[60px] resize-y"
            rows="2"
            placeholder="Why is this being recorded and what evidence supports it?"
            :disabled="createPending"
          ></textarea>
        </div>
        <div>
          <label for="memory-digest" class="label">Digest <span class="normal-case opacity-60">(optional — auto-computed when blank)</span></label>
          <input
            id="memory-digest"
            v-model="createDigest"
            type="text"
            class="input font-mono text-xs"
            placeholder="sha256:…"
            autocomplete="off"
            spellcheck="false"
            :disabled="createPending"
          />
        </div>
        <p v-if="createError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
          {{ createError }}
        </p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="createPending" @click="closeCreate">Cancel</button>
        <button type="submit" form="create-memory-form" class="btn btn-primary" :disabled="createPending || !activeProjectId">
          <Spinner v-if="createPending" :size="14" />
          {{ createPending ? 'Saving…' : 'Store memory' }}
        </button>
      </template>
    </Modal>

    <!-- Memory detail drawer -->
    <SideDrawer
      :open="drawerOpen"
      :title="selectedKey || 'Memory'"
      :subtitle="project ? `Memory · ${project.name}` : 'Memory'"
      width-class="w-full max-w-[640px]"
      @close="closeMemory"
    >
      <div v-if="detailLoading && !entry" class="space-y-4 p-5" aria-busy="true">
        <div class="skeleton h-6 w-1/2"></div>
        <div class="skeleton h-3 w-full"></div>
        <div class="skeleton h-3 w-4/5"></div>
        <div class="skeleton h-36 w-full"></div>
      </div>

      <div v-else-if="detailError && !entry" class="p-5">
        <ErrorBanner :message="detailError" show-retry @retry="retryDetail" />
        <button type="button" class="btn btn-ghost btn-sm mt-3" @click="closeMemory">Close</button>
      </div>

      <div v-else-if="entry" class="space-y-5 p-5">
        <!-- Status / metadata -->
        <section>
          <div class="flex flex-wrap items-center gap-2">
            <span
              class="chip ring-1"
              :class="entry.archived ? 'bg-amber-500/15 text-amber-300 ring-amber-500/30' : 'bg-emerald-500/15 text-emerald-300 ring-emerald-500/30'"
            >
              <span class="h-1.5 w-1.5 rounded-full" :class="entry.archived ? 'bg-amber-400' : 'bg-emerald-400'"></span>
              {{ entry.archived ? 'Archived' : 'Active' }}
            </span>
            <span class="chip bg-brand-500/15 text-brand-400 ring-1 ring-brand-500/30">revision {{ entry.revision }}</span>
            <span v-if="detailLoading" class="inline-flex items-center gap-1 text-[11px] text-mist-400"><Spinner :size="11" /> Refreshing…</span>
          </div>
          <dl class="mt-3 grid grid-cols-1 gap-x-4 gap-y-2 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-[11px] sm:grid-cols-2">
            <div class="min-w-0">
              <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Digest</dt>
              <dd class="font-mono break-all text-mist-300">{{ entry.digest }}</dd>
            </div>
            <div class="min-w-0">
              <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Head hash</dt>
              <dd class="font-mono break-all text-mist-300">{{ entry.head_hash }}</dd>
            </div>
            <div>
              <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Created</dt>
              <dd class="text-mist-300">{{ formatDateTime(entry.created_at) }} · {{ principalName(entry.created_by) }}</dd>
            </div>
            <div>
              <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Updated</dt>
              <dd class="text-mist-300">{{ formatDateTime(entry.updated_at) }} · {{ principalName(entry.updated_by) }}</dd>
            </div>
          </dl>
        </section>

        <!-- Content -->
        <section>
          <h3 class="mb-2 text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Content</h3>
          <pre class="max-h-[320px] overflow-auto rounded-xl border border-ink-700 bg-ink-950/80 p-3.5 font-mono text-[12.5px] leading-relaxed whitespace-pre-wrap break-words text-mist-100">{{ entry.content }}</pre>
        </section>

        <!-- Action error -->
        <div v-if="actionError" class="flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2.5 text-xs text-red-200" role="alert">
          <Icon name="alertTriangle" :size="15" class="mt-0.5 shrink-0" />
          <span class="min-w-0 flex-1 break-words">{{ actionError }}</span>
          <button type="button" class="shrink-0 rounded p-0.5 hover:bg-red-500/20 hover:text-white" aria-label="Dismiss error" @click="actionError = ''">
            <Icon name="x" :size="13" />
          </button>
        </div>

        <!-- Actions -->
        <section class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn btn-secondary btn-sm" :disabled="actionPending !== null" title="Index the current revision for search" @click="indexMemory">
            <Spinner v-if="actionPending === 'index'" :size="13" />
            <Icon v-else name="hash" :size="14" />
            Index
          </button>
          <button
            v-if="!entry.archived"
            type="button"
            class="btn btn-danger btn-sm"
            :disabled="actionPending !== null"
            title="Archive this memory"
            @click="startArchive"
          >
            <Icon name="archive" :size="14" /> Archive
          </button>
          <button
            v-if="entry.archived || canRestore"
            type="button"
            class="btn btn-success btn-sm"
            :disabled="actionPending !== null"
            title="Restore this memory"
            @click="restoreMemory"
          >
            <Spinner v-if="actionPending === 'restore'" :size="13" />
            <Icon v-else name="restore" :size="14" />
            Restore
          </button>
        </section>

        <!-- Archive reason form -->
        <section v-if="archiveOpen" class="rounded-lg border border-ink-700 bg-ink-900/60 p-3">
          <label for="memory-archive-reason" class="label">Archive reason</label>
          <div class="flex flex-wrap items-center gap-2">
            <input
              id="memory-archive-reason"
              v-model="archiveReason"
              type="text"
              class="input input-sm min-w-[180px] flex-1"
              placeholder="Why is this memory being archived?"
              :disabled="actionPending !== null"
              @keydown.enter.prevent="confirmArchive"
              @keydown.esc.prevent="cancelArchive"
            />
            <button type="button" class="btn btn-danger btn-sm" :disabled="actionPending !== null || !archiveReason.trim()" @click="confirmArchive">
              <Spinner v-if="actionPending === 'archive'" :size="12" />
              Confirm archive
            </button>
            <button type="button" class="btn btn-ghost btn-sm" :disabled="actionPending !== null" @click="cancelArchive">Cancel</button>
          </div>
        </section>

        <!-- History -->
        <section class="border-t border-ink-700 pt-4">
          <div class="mb-2.5 flex items-center gap-2">
            <h3 class="flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
              <Icon name="history" :size="15" class="text-brand-400" /> Revision history
            </h3>
            <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">{{ revisions.length }}</span>
          </div>

          <ErrorBanner v-if="historyError" :message="historyError" tone="warning" />
          <p v-else-if="sortedRevisions.length === 0" class="rounded-lg border border-dashed border-ink-700 px-3 py-4 text-center text-xs text-mist-400">
            No revision history available.
          </p>
          <ol v-else class="space-y-2">
            <li v-for="rev in sortedRevisions" :key="rev.id" class="rounded-lg border border-ink-700 bg-ink-900/50 p-3">
              <div class="flex flex-wrap items-center gap-2">
                <span class="chip bg-ink-700/80 font-mono text-mist-200">seq {{ rev.seq }}</span>
                <span class="font-mono text-[11px] text-mist-400" :title="rev.hash">{{ shortHash(rev.hash, 12, 6) }}</span>
                <span v-if="rev.forced" class="chip bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30">forced</span>
                <span class="ml-auto text-[11px] text-mist-400">{{ formatDateTime(rev.created_at) }}</span>
              </div>
              <p class="mt-1.5 text-[11px] text-mist-400">
                {{ principalName(rev.author_principal_id) }} <span v-if="rev.author_kind">· {{ rev.author_kind }}</span> · digest {{ shortHash(rev.digest, 12, 4) }}
              </p>
              <p v-if="rev.rationale" class="mt-2 text-xs leading-relaxed whitespace-pre-wrap break-words text-mist-200">
                {{ rev.rationale }}
              </p>
              <details class="mt-2 text-xs text-mist-300">
                <summary class="cursor-pointer text-[11px] font-medium text-brand-400 select-none hover:underline">Show revision content</summary>
                <pre class="mt-2 max-h-[240px] overflow-auto rounded-lg border border-ink-700 bg-ink-950/80 p-3 font-mono text-[12px] leading-relaxed whitespace-pre-wrap break-words text-mist-200">{{ rev.content }}</pre>
              </details>
            </li>
          </ol>
        </section>
      </div>
    </SideDrawer>
  </div>
</template>
