<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import PaginationStatus from '../components/PaginationStatus.vue'
import ProjectSelect from '../components/ProjectSelect.vue'
import Spinner from '../components/Spinner.vue'
import { ApiError, apiGet, apiPost, errorDetail, errorText } from '../lib/api'
import { formatDateTime, parseEvidence, shortHash, shortId } from '../lib/format'
import { appendPage, DEFAULT_PAGE_SIZE, nextPageOffset, normalizeListPage } from '../lib/pagination'
import { activeProjectId, principalName, profileForPrincipalId } from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import type { ConfirmationRecord, ConflictRecord, Lesson, LessonListResponse, ListPage } from '../lib/types'

type TabKey = 'conflicts' | 'confirmations' | 'reviews' | 'proposed' | 'active'

const enc = encodeURIComponent
const tab = ref<TabKey>('conflicts')
const refreshing = ref(false)

/* ----------------------------- Section state ---------------------------- */

const conflicts = ref<ConflictRecord[]>([])
const conflictsLoading = ref(false)
const conflictsError = ref('')
const conflictsLoaded = ref(false)

const pendingConfs = ref<ConfirmationRecord[]>([])
const pendingLoading = ref(false)
const pendingError = ref('')
const pendingLoaded = ref(false)

const reviews = ref<ConfirmationRecord[]>([])
const reviewsLoading = ref(false)
const reviewsError = ref('')
const reviewsLoaded = ref(false)

const proposed = ref<Lesson[]>([])
const proposedLoading = ref(false)
const proposedLoadingMore = ref(false)
const proposedError = ref('')
const proposedMoreError = ref('')
const proposedLoaded = ref(false)
const proposedPage = ref<ListPage | null>(null)
const proposedTruncated = computed(() => proposedPage.value?.truncated === true)
const proposedHasMore = computed(() => nextPageOffset(proposedPage.value) !== undefined)
let proposedSeq = 0

const active = ref<Lesson[]>([])
const activeLoading = ref(false)
const activeLoadingMore = ref(false)
const activeError = ref('')
const activeMoreError = ref('')
const activeLoaded = ref(false)
const activePage = ref<ListPage | null>(null)
const activeTruncated = computed(() => activePage.value?.truncated === true)
const activeHasMore = computed(() => nextPageOffset(activePage.value) !== undefined)
let activeSeq = 0

/* ------------------------------ Form state ------------------------------ */

const conflictReasons = reactive<Record<string, string>>({})
const confirmReasons = reactive<Record<string, string>>({})
const reviewNotes = reactive<Record<string, string>>({})
const proposeNotes = reactive<Record<string, string>>({})
const retireNotes = reactive<Record<string, string>>({})
const cardErrors = reactive<Record<string, string>>({})
const pendingAction = ref<string | null>(null)
const busy = computed(() => pendingAction.value !== null)

function sectionError(err: unknown, fallback: string): string {
  if (err instanceof ApiError && err.isNotFound) return 'This endpoint is not available on the running server yet.'
  return errorText(err, fallback)
}

function ck(kind: string, id: string): string {
  return `${kind}:${id}`
}

function clearCardError(key: string) {
  delete cardErrors[key]
}

function failCard(key: string, err: unknown, fallback: string) {
  const message = errorText(err, fallback)
  cardErrors[key] = message
  toastError(message, errorDetail(err))
}

function resetSections() {
  conflicts.value = []
  pendingConfs.value = []
  reviews.value = []
  proposed.value = []
  active.value = []
  conflictsError.value = ''
  pendingError.value = ''
  reviewsError.value = ''
  proposedError.value = ''
  proposedMoreError.value = ''
  activeError.value = ''
  activeMoreError.value = ''
  conflictsLoaded.value = false
  pendingLoaded.value = false
  reviewsLoaded.value = false
  proposedLoaded.value = false
  activeLoaded.value = false
  proposedSeq += 1
  activeSeq += 1
  proposedPage.value = null
  proposedLoading.value = false
  proposedLoadingMore.value = false
  activePage.value = null
  activeLoading.value = false
  activeLoadingMore.value = false
  pendingAction.value = null
  for (const rec of [conflictReasons, confirmReasons, reviewNotes, proposeNotes, retireNotes, cardErrors]) {
    for (const k of Object.keys(rec)) delete rec[k]
  }
}

/* -------------------------------- Loaders -------------------------------- */

async function loadConflicts(pid: string) {
  conflictsLoading.value = true
  conflictsError.value = ''
  try {
    const res = await apiGet<{ conflicts?: ConflictRecord[] }>('/v1/conflicts', { project_id: pid })
    if (pid !== activeProjectId.value) return
    conflicts.value = Array.isArray(res?.conflicts) ? res.conflicts : []
  } catch (err) {
    if (pid !== activeProjectId.value) return
    conflictsError.value = sectionError(err, 'Could not load pending conflicts')
  } finally {
    if (pid === activeProjectId.value) {
      conflictsLoading.value = false
      conflictsLoaded.value = true
    }
  }
}

async function loadPending(pid: string) {
  pendingLoading.value = true
  pendingError.value = ''
  try {
    const res = await apiGet<{ confirmations?: ConfirmationRecord[] }>('/v1/confirmations/pending', { project_id: pid })
    if (pid !== activeProjectId.value) return
    pendingConfs.value = Array.isArray(res?.confirmations) ? res.confirmations : []
  } catch (err) {
    if (pid !== activeProjectId.value) return
    pendingError.value = sectionError(err, 'Could not load pending confirmations')
  } finally {
    if (pid === activeProjectId.value) {
      pendingLoading.value = false
      pendingLoaded.value = true
    }
  }
}

async function loadReviews(pid: string) {
  reviewsLoading.value = true
  reviewsError.value = ''
  try {
    const res = await apiGet<{ confirmations?: ConfirmationRecord[] }>('/v1/confirmations/review-queue', { project_id: pid })
    if (pid !== activeProjectId.value) return
    reviews.value = Array.isArray(res?.confirmations) ? res.confirmations : []
  } catch (err) {
    if (pid !== activeProjectId.value) return
    reviewsError.value = sectionError(err, 'Could not load review queue')
  } finally {
    if (pid === activeProjectId.value) {
      reviewsLoading.value = false
      reviewsLoaded.value = true
    }
  }
}

async function loadProposed(pid: string, opts: { append?: boolean } = {}) {
  if (opts.append) {
    if (proposedLoading.value || proposedLoadingMore.value) return
    const offset = nextPageOffset(proposedPage.value)
    if (offset === undefined) return
    const seq = proposedSeq
    proposedLoadingMore.value = true
    proposedMoreError.value = ''
    try {
      const res = await apiGet<LessonListResponse>('/v1/lessons/proposed', {
        project_id: pid,
        limit: DEFAULT_PAGE_SIZE,
        offset,
      })
      if (seq !== proposedSeq || pid !== activeProjectId.value) return
      const items = Array.isArray(res?.lessons) ? res.lessons : []
      proposed.value = appendPage(proposed.value, items, (l) => l.id)
      proposedPage.value = normalizeListPage(res)
    } catch (err) {
      if (seq !== proposedSeq || pid !== activeProjectId.value) return
      proposedMoreError.value = sectionError(err, 'Could not load more proposed lessons')
    } finally {
      if (seq === proposedSeq && pid === activeProjectId.value) proposedLoadingMore.value = false
    }
    return
  }
  const seq = ++proposedSeq
  proposedLoading.value = true
  proposedLoadingMore.value = false
  proposedError.value = ''
  proposedMoreError.value = ''
  proposedPage.value = null
  try {
    const res = await apiGet<LessonListResponse>('/v1/lessons/proposed', {
      project_id: pid,
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
    })
    if (seq !== proposedSeq || pid !== activeProjectId.value) return
    proposed.value = Array.isArray(res?.lessons) ? res.lessons : []
    proposedPage.value = normalizeListPage(res)
  } catch (err) {
    if (seq !== proposedSeq || pid !== activeProjectId.value) return
    proposedError.value = sectionError(err, 'Could not load proposed lessons')
  } finally {
    if (seq === proposedSeq && pid === activeProjectId.value) {
      proposedLoading.value = false
      proposedLoaded.value = true
    }
  }
}

function loadMoreProposed() {
  const pid = activeProjectId.value
  if (pid) void loadProposed(pid, { append: true })
}

async function loadActive(pid: string, opts: { append?: boolean } = {}) {
  if (opts.append) {
    if (activeLoading.value || activeLoadingMore.value) return
    const offset = nextPageOffset(activePage.value)
    if (offset === undefined) return
    const seq = activeSeq
    activeLoadingMore.value = true
    activeMoreError.value = ''
    try {
      const res = await apiGet<LessonListResponse>('/v1/lessons/active', {
        project_id: pid,
        limit: DEFAULT_PAGE_SIZE,
        offset,
      })
      if (seq !== activeSeq || pid !== activeProjectId.value) return
      const items = Array.isArray(res?.lessons) ? res.lessons : []
      active.value = appendPage(active.value, items, (l) => l.id)
      activePage.value = normalizeListPage(res)
    } catch (err) {
      if (seq !== activeSeq || pid !== activeProjectId.value) return
      activeMoreError.value = errorText(err, 'Could not load more active lessons')
    } finally {
      if (seq === activeSeq && pid === activeProjectId.value) activeLoadingMore.value = false
    }
    return
  }
  const seq = ++activeSeq
  activeLoading.value = true
  activeLoadingMore.value = false
  activeError.value = ''
  activeMoreError.value = ''
  activePage.value = null
  try {
    const res = await apiGet<LessonListResponse>('/v1/lessons/active', {
      project_id: pid,
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
    })
    if (seq !== activeSeq || pid !== activeProjectId.value) return
    active.value = Array.isArray(res?.lessons) ? res.lessons : []
    activePage.value = normalizeListPage(res)
  } catch (err) {
    if (seq !== activeSeq || pid !== activeProjectId.value) return
    activeError.value = errorText(err, 'Could not load active lessons')
  } finally {
    if (seq === activeSeq && pid === activeProjectId.value) {
      activeLoading.value = false
      activeLoaded.value = true
    }
  }
}

function loadMoreActive() {
  const pid = activeProjectId.value
  if (pid) void loadActive(pid, { append: true })
}

function loadAll(pid: string): Promise<void> {
  if (!pid) return Promise.resolve()
  return Promise.all([
    loadConflicts(pid),
    loadPending(pid),
    loadReviews(pid),
    loadProposed(pid),
    loadActive(pid),
  ]).then(() => undefined)
}

function reload(section: TabKey) {
  const pid = activeProjectId.value
  if (!pid) return
  if (section === 'conflicts') void loadConflicts(pid)
  else if (section === 'confirmations') void loadPending(pid)
  else if (section === 'reviews') void loadReviews(pid)
  else if (section === 'proposed') void loadProposed(pid)
  else void loadActive(pid)
}

async function refresh() {
  const pid = activeProjectId.value
  if (!pid || refreshing.value) return
  refreshing.value = true
  try {
    await loadAll(pid)
  } finally {
    refreshing.value = false
  }
}

watch(
  activeProjectId,
  (pid, prev) => {
    if (prev !== undefined) resetSections()
    if (pid) void loadAll(pid)
  },
  { immediate: true },
)

/* -------------------------------- Tabs ----------------------------------- */

interface TabDef {
  key: TabKey
  label: string
  icon: string
  count: number | null
  truncated?: boolean
  error: boolean
}

const tabs = computed<TabDef[]>(() => [
  { key: 'conflicts', label: 'Conflicts', icon: 'alertTriangle', count: conflictsLoaded.value ? conflicts.value.length : null, error: !!conflictsError.value },
  { key: 'confirmations', label: 'Confirmations', icon: 'shield', count: pendingLoaded.value ? pendingConfs.value.length : null, error: !!pendingError.value },
  { key: 'reviews', label: 'Review queue', icon: 'clock', count: reviewsLoaded.value ? reviews.value.length : null, error: !!reviewsError.value },
  { key: 'proposed', label: 'Proposed lessons', icon: 'sparkles', count: proposedLoaded.value ? proposed.value.length : null, truncated: proposedTruncated.value, error: !!proposedError.value },
  { key: 'active', label: 'Active lessons', icon: 'bolt', count: activeLoaded.value ? active.value.length : null, truncated: activeTruncated.value, error: !!activeError.value },
])

function tabCountLabel(t: TabDef): string {
  if (t.error) return '!'
  if (t.count === null) return '…'
  return t.truncated ? `${t.count}+` : String(t.count)
}

const totalPending = computed(() => conflicts.value.length + pendingConfs.value.length + reviews.value.length + proposed.value.length)
const totalPendingTruncated = computed(() => proposedTruncated.value)

/* ------------------------------- Actions --------------------------------- */

async function resolveConflict(c: ConflictRecord) {
  const pid = activeProjectId.value
  if (!pid || busy.value) return
  const key = ck('conflict', c.id)
  const reason = (conflictReasons[c.id] ?? '').trim()
  if (!reason) return
  pendingAction.value = key
  clearCardError(key)
  try {
    await apiPost(`/v1/conflicts/${enc(c.id)}/resolve`, { state: 'resolved_by_user', reason })
    delete conflictReasons[c.id]
    toastSuccess('Conflict resolved', `Marked resolved_by_user · ${shortId(c.id)}`)
    await loadConflicts(pid)
  } catch (err) {
    failCard(key, err, 'Could not resolve conflict')
  } finally {
    pendingAction.value = null
  }
}

async function decideConfirmation(c: ConfirmationRecord, approve: boolean) {
  const pid = activeProjectId.value
  if (!pid || busy.value) return
  const key = ck('confirm', c.id)
  const reason = (confirmReasons[c.id] ?? '').trim()
  pendingAction.value = key + (approve ? ':approve' : ':deny')
  clearCardError(key)
  try {
    await apiPost(`/v1/confirmations/${enc(c.id)}/decision`, { approve, reason })
    delete confirmReasons[c.id]
    toastSuccess(approve ? 'Confirmation approved' : 'Confirmation denied', c.action_type || shortId(c.id))
    await Promise.all([loadPending(pid), loadReviews(pid)])
  } catch (err) {
    failCard(key, err, approve ? 'Could not approve confirmation' : 'Could not deny confirmation')
  } finally {
    pendingAction.value = null
  }
}

async function submitReview(c: ConfirmationRecord) {
  const pid = activeProjectId.value
  if (!pid || busy.value) return
  const key = ck('review', c.id)
  const notes = (reviewNotes[c.id] ?? '').trim()
  if (!notes) return
  pendingAction.value = key
  clearCardError(key)
  try {
    await apiPost(`/v1/confirmations/${enc(c.id)}/review`, { notes })
    delete reviewNotes[c.id]
    toastSuccess('Review submitted', c.action_type || shortId(c.id))
    await loadReviews(pid)
  } catch (err) {
    failCard(key, err, 'Could not submit review')
  } finally {
    pendingAction.value = null
  }
}

async function reviewLesson(l: Lesson, decision: 'approve' | 'reject') {
  const pid = activeProjectId.value
  if (!pid || busy.value) return
  const key = ck('lesson-review', l.id)
  const note = (proposeNotes[l.id] ?? '').trim()
  pendingAction.value = key + ':' + decision
  clearCardError(key)
  try {
    await apiPost(`/v1/lessons/${enc(l.id)}/review`, { decision, note })
    delete proposeNotes[l.id]
    toastSuccess(decision === 'approve' ? 'Lesson approved' : 'Lesson rejected', l.title)
    await Promise.all([loadProposed(pid), loadActive(pid)])
  } catch (err) {
    failCard(key, err, decision === 'approve' ? 'Could not approve lesson' : 'Could not reject lesson')
  } finally {
    pendingAction.value = null
  }
}

async function retireLesson(l: Lesson) {
  const pid = activeProjectId.value
  if (!pid || busy.value) return
  const key = ck('lesson-retire', l.id)
  const note = (retireNotes[l.id] ?? '').trim()
  if (!note) return
  pendingAction.value = key
  clearCardError(key)
  try {
    await apiPost(`/v1/lessons/${enc(l.id)}/retire`, { note })
    delete retireNotes[l.id]
    toastSuccess('Lesson retired', l.title)
    await loadActive(pid)
  } catch (err) {
    failCard(key, err, 'Could not retire lesson')
  } finally {
    pendingAction.value = null
  }
}

/* ------------------------------- Helpers --------------------------------- */

function modeChip(mode: string | null | undefined): string {
  const m = (mode ?? '').toLowerCase()
  if (m === 'turbo') return 'bg-rose-500/15 text-rose-300 ring-1 ring-rose-500/30'
  if (m === 'auto') return 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
  if (m === 'interactive') return 'bg-sky-500/15 text-sky-300 ring-1 ring-sky-500/30'
  return 'bg-ink-700/70 text-mist-300 ring-1 ring-ink-600'
}

function stateChip(state: string | null | undefined): string {
  const s = (state ?? '').toLowerCase()
  if (s.includes('approve') || s.includes('resolved') || s.includes('active')) return 'bg-emerald-500/15 text-emerald-300 ring-1 ring-emerald-500/30'
  if (s.includes('deny') || s.includes('denied') || s.includes('reject') || s.includes('expired') || s.includes('blocked')) return 'bg-red-500/15 text-red-300 ring-1 ring-red-500/30'
  if (s.includes('pending') || s.includes('open') || s.includes('proposed') || s.includes('await')) return 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
  return 'bg-ink-700/70 text-mist-300 ring-1 ring-ink-600'
}

function evidenceOf(l: Lesson): string[] {
  return parseEvidence(l.evidence_json)
}

function agentMeta(principalId: string | null | undefined): string {
  if (!principalId) return ''
  const profile = profileForPrincipalId(principalId)
  if (!profile) return ''
  return [profile.provider, profile.model].filter(Boolean).join(' / ')
}

const activePath = computed(() => activeProjectId.value)
</script>

<template>
  <div class="flex h-full flex-col">
    <!-- Header -->
    <header class="shrink-0 border-b border-ink-700/70 bg-ink-900/60 px-5 pt-3 pb-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-xs text-mist-400">{{ activePath ? 'Project queues' : 'Queues' }}</p>
          <h1 class="mt-0.5 flex items-center gap-2 text-xl font-bold tracking-tight text-mist-100">
            <Icon name="queues" :size="20" class="text-brand-400" /> Queues
          </h1>
          <p class="mt-1 text-[13px] text-mist-400">
            Decisions waiting on a human: conflicts, blocking confirmations, reviews and lessons.
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <ProjectSelect aria-label="Select project for queues" placeholder="Select a project…" />
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="!activeProjectId || refreshing"
            title="Refresh all queues"
            @click="refresh"
          >
            <Spinner v-if="refreshing" :size="13" />
            <Icon v-else name="refresh" :size="14" />
            Refresh
          </button>
        </div>
      </div>
    </header>

    <!-- Body -->
    <div class="min-h-0 flex-1 overflow-y-auto">
      <div v-if="!activeProjectId" class="p-5">
        <EmptyState
          icon="queues"
          title="Choose a project to open its queues"
          description="Conflicts, confirmations, reviews and lessons are scoped per project. Select a project above to see what needs attention."
        />
      </div>

      <div v-else class="mx-auto max-w-5xl px-5 py-4">
        <!-- Tabs -->
        <div class="flex flex-wrap items-center gap-1.5 border-b border-ink-700 pb-2" role="tablist" aria-label="Queue sections">
          <button
            v-for="t in tabs"
            :key="t.key"
            type="button"
            role="tab"
            :aria-selected="tab === t.key"
            class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
            :class="
              tab === t.key
                ? 'bg-brand-500/15 text-mist-100 ring-1 ring-brand-500/35'
                : 'text-mist-400 hover:bg-ink-750 hover:text-mist-200'
            "
            @click="tab = t.key"
          >
            <Icon :name="t.icon" :size="14" :class="tab === t.key ? 'text-brand-400' : ''" />
            {{ t.label }}
            <span
              class="rounded-md px-1.5 py-0.5 text-[10px] font-semibold tabular-nums"
              :class="
                t.error
                  ? 'bg-red-500/15 text-red-300'
                  : (t.count ?? 0) > 0
                    ? 'bg-brand-500/20 text-mist-100'
                    : 'bg-ink-700/70 text-mist-400'
              "
            >
              {{ tabCountLabel(t) }}
            </span>
          </button>
          <span v-if="totalPending > 0" class="ml-auto hidden text-[11px] text-mist-400 sm:inline">
            {{ totalPending }}{{ totalPendingTruncated ? '+' : '' }} item{{ totalPending === 1 && !totalPendingTruncated ? '' : 's' }} waiting
          </span>
        </div>

        <!-- ============================ Conflicts ============================ -->
        <section v-if="tab === 'conflicts'" class="mt-4" role="tabpanel" aria-label="Pending conflicts">
          <div v-if="conflictsLoading && conflicts.length === 0" class="space-y-3" aria-busy="true">
            <div v-for="n in 2" :key="n" class="skeleton h-40 rounded-xl"></div>
          </div>
          <ErrorBanner
            v-else-if="conflictsError"
            :message="conflictsError"
            tone="warning"
            show-retry
            @retry="reload('conflicts')"
          />
          <EmptyState
            v-else-if="conflicts.length === 0"
            icon="shield"
            title="No pending conflicts"
            description="Conflicting memory, instruction or policy contenders that need a human decision will appear here."
          />
          <ul v-else class="space-y-3">
            <li v-for="c in conflicts" :key="c.id" class="card p-4">
              <div class="flex flex-wrap items-center gap-2">
                <span class="chip bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30">
                  <Icon name="alertTriangle" :size="11" /> {{ c.kind || 'conflict' }}
                </span>
                <span class="chip" :class="stateChip(c.state)">{{ c.state || 'open' }}</span>
                <span v-if="c.automated" class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">automated</span>
                <span v-if="c.policy_floor_applied" class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600" :title="`Policy floor applied: ${c.policy_floor_applied}`">
                  floor: {{ c.policy_floor_applied }}
                </span>
                <span class="ml-auto font-mono text-[11px] text-mist-400" :title="c.id">{{ shortId(c.id) }}</span>
              </div>

              <dl class="mt-3 grid grid-cols-1 gap-x-4 gap-y-1.5 text-xs sm:grid-cols-2">
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Scope:</dt>
                  <dd class="min-w-0 break-words text-mist-200">{{ c.scope || '—' }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Requester:</dt>
                  <dd class="min-w-0 break-words text-mist-200">
                    {{ principalName(c.requester_principal_id) }}
                    <span v-if="c.requester_kind" class="text-mist-400">({{ c.requester_kind }})</span>
                  </dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Created:</dt>
                  <dd class="text-mist-200">{{ formatDateTime(c.created_at) }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Deadline:</dt>
                  <dd class="text-mist-200">{{ c.deadline ? formatDateTime(c.deadline) : 'None' }}</dd>
                </div>
              </dl>

              <div v-if="c.contenders && c.contenders.length" class="mt-3 space-y-1.5">
                <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Contenders ({{ c.contenders.length }})</p>
                <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <div v-for="(ct, idx) in c.contenders" :key="idx" class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2 text-xs">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="chip bg-ink-700/80 text-mist-200">{{ ct.source || 'source' }}</span>
                      <span class="text-[11px] text-mist-400">{{ ct.scope }}</span>
                    </div>
                    <p class="mt-1 text-[11px] text-mist-400">Author: <span class="text-mist-300">{{ ct.author || '—' }}</span></p>
                    <p class="mt-1 leading-relaxed break-words text-mist-200">{{ ct.consequence || 'No consequence recorded.' }}</p>
                  </div>
                </div>
              </div>

              <div v-if="cardErrors[ck('conflict', c.id)]" class="mt-3 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
                <Icon name="alertTriangle" :size="14" class="mt-0.5 shrink-0" />
                <span class="min-w-0 flex-1 break-words">{{ cardErrors[ck('conflict', c.id)] }}</span>
              </div>

              <form class="mt-3 flex flex-wrap items-end gap-2 border-t border-ink-700/70 pt-3" @submit.prevent="resolveConflict(c)">
                <div class="min-w-[200px] flex-1">
                  <label :for="`conflict-reason-${c.id}`" class="label">Resolution reason</label>
                  <input
                    :id="`conflict-reason-${c.id}`"
                    v-model="conflictReasons[c.id]"
                    type="text"
                    class="input input-sm"
                    placeholder="Why are you resolving this conflict, and in favor of what?"
                    :disabled="busy"
                  />
                </div>
                <span class="chip hidden bg-ink-700/70 text-mist-400 ring-1 ring-ink-600 sm:inline-flex" title="Resolution state sent to the API">
                  resolved_by_user
                </span>
                <button
                  type="submit"
                  class="btn btn-primary btn-sm"
                  :disabled="busy || !(conflictReasons[c.id] ?? '').trim()"
                  :title="(conflictReasons[c.id] ?? '').trim() ? 'Resolve as user with this reason' : 'Enter a reason to resolve'"
                >
                  <Spinner v-if="pendingAction === ck('conflict', c.id)" :size="12" />
                  <Icon v-else name="check" :size="13" />
                  Resolve
                </button>
              </form>
            </li>
          </ul>
        </section>

        <!-- ======================= Pending confirmations ======================= -->
        <section v-else-if="tab === 'confirmations'" class="mt-4" role="tabpanel" aria-label="Blocking confirmations">
          <div v-if="pendingLoading && pendingConfs.length === 0" class="space-y-3" aria-busy="true">
            <div v-for="n in 2" :key="n" class="skeleton h-40 rounded-xl"></div>
          </div>
          <ErrorBanner
            v-else-if="pendingError"
            :message="pendingError"
            tone="warning"
            show-retry
            @retry="reload('confirmations')"
          />
          <EmptyState
            v-else-if="pendingConfs.length === 0"
            icon="shield"
            title="No blocking confirmations"
            description="Destructive actions that need an approval decision from a different principal will appear here."
          />
          <ul v-else class="space-y-3">
            <li v-for="c in pendingConfs" :key="c.id" class="card p-4">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="text-[13px] font-semibold text-mist-100">{{ c.action_type || 'Destructive action' }}</h3>
                <span class="chip" :class="stateChip(c.state)">{{ c.state || 'pending' }}</span>
                <span class="chip" :class="modeChip(c.execution_mode)" :title="`Execution mode (${c.mode_source || 'declared'})`">
                  {{ c.execution_mode || 'unknown' }}
                </span>
                <span v-if="c.requires_blocking" class="chip bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30">blocking</span>
                <span class="ml-auto font-mono text-[11px] text-mist-400" :title="c.id">{{ shortId(c.id) }}</span>
              </div>

              <dl class="mt-3 grid grid-cols-1 gap-x-4 gap-y-1.5 text-xs sm:grid-cols-2">
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Target:</dt>
                  <dd class="min-w-0 break-words text-mist-200">
                    {{ c.target_type || '—' }} <span class="text-mist-400">/</span>
                    <code class="font-mono text-[11px] text-mist-300">{{ c.target_id || '—' }}</code>
                    <span v-if="c.target_version" class="text-mist-400">@ {{ c.target_version }}</span>
                  </dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Digest:</dt>
                  <dd class="font-mono text-[11px] text-mist-300" :title="c.action_digest">{{ shortHash(c.action_digest, 14, 6) }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Requester:</dt>
                  <dd class="min-w-0 break-words text-mist-200">
                    {{ principalName(c.requester_principal_id) }}
                    <span v-if="c.requester_kind" class="text-mist-400">({{ c.requester_kind }})</span>
                    <span v-if="agentMeta(c.requester_principal_id)" class="block text-[11px] text-mist-400">{{ agentMeta(c.requester_principal_id) }}</span>
                  </dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Expires:</dt>
                  <dd class="text-mist-200">{{ c.expires_at ? formatDateTime(c.expires_at) : 'No expiry' }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Created:</dt>
                  <dd class="text-mist-200">{{ formatDateTime(c.created_at) }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Mode source:</dt>
                  <dd class="text-mist-200">{{ c.mode_source || 'declared' }}</dd>
                </div>
              </dl>

              <div v-if="cardErrors[ck('confirm', c.id)]" class="mt-3 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
                <Icon name="alertTriangle" :size="14" class="mt-0.5 shrink-0" />
                <span class="min-w-0 flex-1 break-words">{{ cardErrors[ck('confirm', c.id)] }}</span>
              </div>

              <div class="mt-3 space-y-2 border-t border-ink-700/70 pt-3">
                <div>
                  <label :for="`confirm-reason-${c.id}`" class="label">Decision reason <span class="normal-case opacity-60">(optional)</span></label>
                  <input
                    :id="`confirm-reason-${c.id}`"
                    v-model="confirmReasons[c.id]"
                    type="text"
                    class="input input-sm"
                    placeholder="Add context for the audit trail…"
                    :disabled="busy"
                  />
                </div>
                <div class="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    class="btn btn-success btn-sm"
                    :disabled="busy"
                    title="Approve this destructive action"
                    @click="decideConfirmation(c, true)"
                  >
                    <Spinner v-if="pendingAction === ck('confirm', c.id) + ':approve'" :size="12" />
                    <Icon v-else name="check" :size="13" />
                    Approve
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger btn-sm"
                    :disabled="busy"
                    title="Deny this destructive action"
                    @click="decideConfirmation(c, false)"
                  >
                    <Spinner v-if="pendingAction === ck('confirm', c.id) + ':deny'" :size="12" />
                    <Icon v-else name="x" :size="13" />
                    Deny
                  </button>
                  <span class="text-[11px] text-mist-400">The approver must be a different principal from the requester.</span>
                </div>
              </div>
            </li>
          </ul>
        </section>

        <!-- ============================ Review queue ============================ -->
        <section v-else-if="tab === 'reviews'" class="mt-4" role="tabpanel" aria-label="Review queue">
          <div v-if="reviewsLoading && reviews.length === 0" class="space-y-3" aria-busy="true">
            <div v-for="n in 2" :key="n" class="skeleton h-36 rounded-xl"></div>
          </div>
          <ErrorBanner v-else-if="reviewsError" :message="reviewsError" tone="warning" show-retry @retry="reload('reviews')" />
          <EmptyState
            v-else-if="reviews.length === 0"
            icon="clock"
            title="Review queue is empty"
            description="Non-blocking actions that were recorded and now await a post-hoc review will appear here."
          />
          <ul v-else class="space-y-3">
            <li v-for="c in reviews" :key="c.id" class="card p-4">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="text-[13px] font-semibold text-mist-100">{{ c.action_type || 'Recorded action' }}</h3>
                <span class="chip" :class="stateChip(c.state)">{{ c.state || 'recorded' }}</span>
                <span class="chip" :class="modeChip(c.execution_mode)">{{ c.execution_mode || 'unknown' }}</span>
                <span v-if="c.review_state" class="chip bg-sky-500/15 text-sky-300 ring-1 ring-sky-500/30">review: {{ c.review_state }}</span>
                <span class="ml-auto font-mono text-[11px] text-mist-400" :title="c.id">{{ shortId(c.id) }}</span>
              </div>
              <dl class="mt-3 grid grid-cols-1 gap-x-4 gap-y-1.5 text-xs sm:grid-cols-2">
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Target:</dt>
                  <dd class="min-w-0 break-words text-mist-200">
                    {{ c.target_type || '—' }} <span class="text-mist-400">/</span>
                    <code class="font-mono text-[11px] text-mist-300">{{ c.target_id || '—' }}</code>
                    <span v-if="c.target_version" class="text-mist-400">@ {{ c.target_version }}</span>
                  </dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Requester:</dt>
                  <dd class="min-w-0 break-words text-mist-200">{{ principalName(c.requester_principal_id) }}</dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Decided by:</dt>
                  <dd class="min-w-0 break-words text-mist-200">
                    {{ c.approver_principal_id ? principalName(c.approver_principal_id) : '—' }}
                    <span v-if="c.decided_at" class="text-mist-400"> · {{ formatDateTime(c.decided_at) }}</span>
                  </dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-mist-400">Created:</dt>
                  <dd class="text-mist-200">{{ formatDateTime(c.created_at) }}</dd>
                </div>
                <div v-if="c.review_notes" class="flex gap-1.5 sm:col-span-2">
                  <dt class="shrink-0 text-mist-400">Existing review notes:</dt>
                  <dd class="min-w-0 break-words text-mist-200">{{ c.review_notes }}</dd>
                </div>
              </dl>

              <div v-if="cardErrors[ck('review', c.id)]" class="mt-3 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
                <Icon name="alertTriangle" :size="14" class="mt-0.5 shrink-0" />
                <span class="min-w-0 flex-1 break-words">{{ cardErrors[ck('review', c.id)] }}</span>
              </div>

              <form class="mt-3 flex flex-wrap items-end gap-2 border-t border-ink-700/70 pt-3" @submit.prevent="submitReview(c)">
                <div class="min-w-[200px] flex-1">
                  <label :for="`review-notes-${c.id}`" class="label">Review notes</label>
                  <input
                    :id="`review-notes-${c.id}`"
                    v-model="reviewNotes[c.id]"
                    type="text"
                    class="input input-sm"
                    placeholder="Record what you reviewed and any follow-up…"
                    :disabled="busy"
                  />
                </div>
                <button
                  type="submit"
                  class="btn btn-primary btn-sm"
                  :disabled="busy || !(reviewNotes[c.id] ?? '').trim()"
                  :title="(reviewNotes[c.id] ?? '').trim() ? 'Submit review notes' : 'Enter review notes first'"
                >
                  <Spinner v-if="pendingAction === ck('review', c.id)" :size="12" />
                  <Icon v-else name="check" :size="13" />
                  Submit review
                </button>
              </form>
            </li>
          </ul>
        </section>

        <!-- =========================== Proposed lessons =========================== -->
        <section v-else-if="tab === 'proposed'" class="mt-4" role="tabpanel" aria-label="Proposed lessons">
          <div v-if="proposedLoading && proposed.length === 0" class="space-y-3" aria-busy="true">
            <div v-for="n in 2" :key="n" class="skeleton h-40 rounded-xl"></div>
          </div>
          <ErrorBanner v-else-if="proposedError" :message="proposedError" tone="warning" show-retry @retry="reload('proposed')" />
          <EmptyState
            v-else-if="proposed.length === 0"
            icon="sparkles"
            title="No proposed lessons"
            description="Lesson candidates proposed from mistakes and feedback will appear here for approval or rejection."
          />
          <ul v-else class="space-y-3">
            <li v-for="l in proposed" :key="l.id" class="card p-4">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="min-w-0 text-[13px] font-semibold text-mist-100">{{ l.title }}</h3>
                <span class="chip" :class="stateChip(l.status)">{{ l.status || 'proposed' }}</span>
                <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ l.scope || 'project' }}</span>
                <span class="ml-auto font-mono text-[11px] text-mist-400" :title="l.id">{{ shortId(l.id) }}</span>
              </div>
              <div class="mt-3 space-y-2 text-xs">
                <div class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2">
                  <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Rule</p>
                  <p class="mt-0.5 leading-relaxed whitespace-pre-wrap break-words text-mist-100">{{ l.rule }}</p>
                </div>
                <div class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2">
                  <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Condition</p>
                  <p class="mt-0.5 leading-relaxed whitespace-pre-wrap break-words text-mist-200">{{ l.condition || '—' }}</p>
                </div>
                <div v-if="evidenceOf(l).length" class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2">
                  <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Evidence</p>
                  <ul class="mt-1 list-disc space-y-1 pl-4 text-mist-200">
                    <li v-for="(ev, i) in evidenceOf(l)" :key="i" class="break-words">{{ ev }}</li>
                  </ul>
                </div>
              </div>
              <p class="mt-2.5 text-[11px] text-mist-400">
                Proposed by {{ principalName(l.proposed_by) }} · {{ formatDateTime(l.created_at) }}
                <span v-if="l.expires_at"> · expires {{ formatDateTime(l.expires_at) }}</span>
              </p>

              <div v-if="cardErrors[ck('lesson-review', l.id)]" class="mt-3 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
                <Icon name="alertTriangle" :size="14" class="mt-0.5 shrink-0" />
                <span class="min-w-0 flex-1 break-words">{{ cardErrors[ck('lesson-review', l.id)] }}</span>
              </div>

              <div class="mt-3 space-y-2 border-t border-ink-700/70 pt-3">
                <div>
                  <label :for="`lesson-note-${l.id}`" class="label">Review note <span class="normal-case opacity-60">(optional)</span></label>
                  <input
                    :id="`lesson-note-${l.id}`"
                    v-model="proposeNotes[l.id]"
                    type="text"
                    class="input input-sm"
                    placeholder="Why should this lesson be approved or rejected?"
                    :disabled="busy"
                  />
                </div>
                <div class="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    class="btn btn-success btn-sm"
                    :disabled="busy"
                    title="Approve this lesson and make it active"
                    @click="reviewLesson(l, 'approve')"
                  >
                    <Spinner v-if="pendingAction === ck('lesson-review', l.id) + ':approve'" :size="12" />
                    <Icon v-else name="check" :size="13" />
                    Approve
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger btn-sm"
                    :disabled="busy"
                    title="Reject this lesson candidate"
                    @click="reviewLesson(l, 'reject')"
                  >
                    <Spinner v-if="pendingAction === ck('lesson-review', l.id) + ':reject'" :size="12" />
                    <Icon v-else name="x" :size="13" />
                    Reject
                  </button>
                </div>
              </div>
            </li>
          </ul>

          <PaginationStatus
            :loaded="proposed.length"
            label="proposed lessons"
            :truncated="proposedTruncated"
            :has-more="proposedHasMore"
            :loading-more="proposedLoadingMore"
            :error="proposedMoreError"
            @load-more="loadMoreProposed"
          />
        </section>

        <!-- ============================ Active lessons ============================ -->
        <section v-else class="mt-4" role="tabpanel" aria-label="Active lessons">
          <div v-if="activeLoading && active.length === 0" class="space-y-3" aria-busy="true">
            <div v-for="n in 2" :key="n" class="skeleton h-36 rounded-xl"></div>
          </div>
          <ErrorBanner v-else-if="activeError" :message="activeError" show-retry @retry="reload('active')" />
          <EmptyState
            v-else-if="active.length === 0"
            icon="bolt"
            title="No active lessons"
            description="Approved lessons currently guiding work in this project will appear here. Retire a lesson when it no longer applies."
          />
          <ul v-else class="space-y-3">
            <li v-for="l in active" :key="l.id" class="card p-4">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="min-w-0 text-[13px] font-semibold text-mist-100">{{ l.title }}</h3>
                <span class="chip" :class="stateChip(l.status || 'active')">{{ l.status || 'active' }}</span>
                <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ l.scope || 'project' }}</span>
                <span class="ml-auto font-mono text-[11px] text-mist-400" :title="l.id">{{ shortId(l.id) }}</span>
              </div>
              <div class="mt-3 space-y-2 text-xs">
                <div class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2">
                  <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Rule</p>
                  <p class="mt-0.5 leading-relaxed whitespace-pre-wrap break-words text-mist-100">{{ l.rule }}</p>
                </div>
                <div class="rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2">
                  <p class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Condition</p>
                  <p class="mt-0.5 leading-relaxed whitespace-pre-wrap break-words text-mist-200">{{ l.condition || '—' }}</p>
                </div>
              </div>
              <p class="mt-2.5 text-[11px] text-mist-400">
                Proposed by {{ principalName(l.proposed_by) }}
                <span v-if="l.reviewed_by"> · reviewed by {{ principalName(l.reviewed_by) }}</span>
                · {{ formatDateTime(l.created_at) }}
                <span v-if="l.expires_at"> · expires {{ formatDateTime(l.expires_at) }}</span>
              </p>
              <p v-if="l.review_note" class="mt-1.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2 text-xs leading-relaxed break-words text-mist-300">
                <span class="text-mist-400">Review note:</span> {{ l.review_note }}
              </p>

              <div v-if="cardErrors[ck('lesson-retire', l.id)]" class="mt-3 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
                <Icon name="alertTriangle" :size="14" class="mt-0.5 shrink-0" />
                <span class="min-w-0 flex-1 break-words">{{ cardErrors[ck('lesson-retire', l.id)] }}</span>
              </div>

              <form class="mt-3 flex flex-wrap items-end gap-2 border-t border-ink-700/70 pt-3" @submit.prevent="retireLesson(l)">
                <div class="min-w-[200px] flex-1">
                  <label :for="`retire-note-${l.id}`" class="label">Retire note</label>
                  <input
                    :id="`retire-note-${l.id}`"
                    v-model="retireNotes[l.id]"
                    type="text"
                    class="input input-sm"
                    placeholder="Why is this lesson being retired?"
                    :disabled="busy"
                  />
                </div>
                <button
                  type="submit"
                  class="btn btn-danger btn-sm"
                  :disabled="busy || !(retireNotes[l.id] ?? '').trim()"
                  :title="(retireNotes[l.id] ?? '').trim() ? 'Retire this lesson' : 'Enter a note to retire'"
                >
                  <Spinner v-if="pendingAction === ck('lesson-retire', l.id)" :size="12" />
                  <Icon v-else name="archive" :size="13" />
                  Retire
                </button>
              </form>
            </li>
          </ul>

          <PaginationStatus
            :loaded="active.length"
            label="active lessons"
            :truncated="activeTruncated"
            :has-more="activeHasMore"
            :loading-more="activeLoadingMore"
            :error="activeMoreError"
            @load-more="loadMoreActive"
          />
        </section>
      </div>
    </div>
  </div>
</template>
