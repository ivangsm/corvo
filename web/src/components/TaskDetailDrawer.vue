<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import PriorityBadge from './PriorityBadge.vue'
import SideDrawer from './SideDrawer.vue'
import Spinner from './Spinner.vue'
import StatusPill from './StatusPill.vue'
import { apiGet, apiPost, errorDetail, errorText } from '../lib/api'
import {
  allowedTransitions,
  clampInt,
  formatDate,
  formatDateTime,
  formatDuration,
  leaseCountdown,
  shortId,
  statusLabel,
} from '../lib/format'
import {
  activeProject,
  activeProjectId,
  activeTimers,
  applyTask,
  ensureStats,
  ensureWorkflow,
  principalName,
  refreshProject,
  startTimerForTask,
  stopTimerForTask,
  tasksCache,
  workflowCache,
} from '../lib/store'
import { openAddTask } from '../lib/taskModal'
import { toastError, toastSuccess } from '../lib/toast'
import type { Handoff, Task, TimeEntry } from '../lib/types'

const props = defineProps<{ taskId: string | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'openTask', taskId: string): void }>()

const enc = encodeURIComponent

const detailLoading = ref(false)
const detailError = ref('')
const actionError = ref('')
const pending = ref<string | null>(null)

const leaseInput = ref('')
const claimTtl = ref<number | string>(60)
const renewTtl = ref<number | string>(60)

const transitionTo = ref('')
const transitionRationale = ref('')

const handoffOutcome = ref('PASS')
const handoffSummary = ref('')
const handoffEvidence = ref('')
const handoffComplete = ref(false)
const handoffToStatus = ref('')

const timeDuration = ref<number | string>(60)
const timeNotes = ref('')
const timerNotes = ref('')

const now = ref(Date.now())
let ticker: number | undefined

const open = computed(() => !!props.taskId)
const pid = computed(() => activeProjectId.value)
const tasks = computed<Task[]>(() => (pid.value ? (tasksCache[pid.value]?.tasks ?? []) : []))
const task = computed<Task | null>(() =>
  props.taskId ? (tasks.value.find((t) => t.id === props.taskId) ?? null) : null,
)
const workflow = computed(() => (pid.value ? (workflowCache[pid.value]?.workflow ?? null) : null))
const workflowEntry = computed(() => (pid.value ? workflowCache[pid.value] : undefined))
const allowed = computed(() => allowedTransitions(workflow.value, task.value?.status ?? ''))
const leaseActiveNow = computed(() => {
  const tick = now.value
  const t = task.value
  if (!t?.lease_id || !t.lease_expires_at) return false
  const d = new Date(t.lease_expires_at).getTime()
  return Number.isFinite(d) && d > tick
})
const leaseRemaining = computed(() => {
  // depend on tick so the countdown refreshes continuously
  void now.value
  return task.value ? leaseCountdown(task.value.lease_expires_at) : ''
})
const children = computed<Task[]>(() => {
  const t = task.value
  if (!t) return []
  return tasks.value.filter((c) => c.parent_task_id === t.id)
})
const parentTask = computed<Task | null>(() => {
  const t = task.value
  if (!t?.parent_task_id) return null
  return tasks.value.find((p) => p.id === t.parent_task_id) ?? null
})
const activeTimer = computed<TimeEntry | null>(() => (task.value ? (activeTimers[task.value.id] ?? null) : null))
const timerElapsed = computed(() => formatClock(secondsSince(activeTimer.value?.started_at, now.value)))
const workflowVersionNote = computed(() => {
  const t = task.value
  const w = workflow.value
  if (!t || !w) return ''
  if (t.workflow_version !== w.version) {
    return `Task is pinned to workflow v${t.workflow_version}; the project's current workflow is v${w.version}.`
  }
  return ''
})
const busy = computed(() => pending.value !== null)

function formatClock(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(h)}:${pad(m)}:${pad(sec)}`
}

function secondsSince(iso: string | null | undefined, at: number): number {
  if (!iso) return 0
  const start = new Date(iso).getTime()
  if (!Number.isFinite(start)) return 0
  return (at - start) / 1000
}

function fail(err: unknown, fallback: string) {
  const message = errorText(err, fallback)
  actionError.value = message
  toastError(message, errorDetail(err))
}

function localError(message: string) {
  actionError.value = message
  toastError(message)
}

async function loadDetail(showLoader = true) {
  const projectId = pid.value
  const id = props.taskId
  if (!projectId || !id) return
  if (showLoader && !task.value) detailLoading.value = true
  detailError.value = ''
  try {
    const fresh = await apiGet<Task>(`/v1/projects/${enc(projectId)}/tasks/${enc(id)}`)
    applyTask(projectId, fresh)
  } catch (err) {
    if (!task.value) detailError.value = errorText(err, 'Could not load task details')
  } finally {
    detailLoading.value = false
  }
}

function retryDetail() {
  void loadDetail(true)
}

watch(
  () => props.taskId,
  (id) => {
    actionError.value = ''
    detailError.value = ''
    transitionTo.value = ''
    transitionRationale.value = ''
    handoffOutcome.value = 'PASS'
    handoffSummary.value = ''
    handoffEvidence.value = ''
    handoffComplete.value = false
    handoffToStatus.value = ''
    timeDuration.value = 60
    timeNotes.value = ''
    timerNotes.value = ''
    if (id && pid.value) {
      void ensureWorkflow(pid.value).catch(() => undefined)
      void loadDetail(true)
    }
  },
  { immediate: true },
)

watch(pid, (projectId) => {
  if (projectId && props.taskId) {
    void ensureWorkflow(projectId).catch(() => undefined)
    void loadDetail(true)
  }
})

watch(
  [() => props.taskId, () => task.value?.lease_id],
  () => {
    leaseInput.value = task.value?.lease_id ?? ''
  },
  { immediate: true },
)

watch(
  () => task.value?.status,
  () => {
    transitionTo.value = ''
    handoffComplete.value = false
    handoffToStatus.value = ''
  },
)

watch(allowed, (list) => {
  if (transitionTo.value && !list.includes(transitionTo.value)) transitionTo.value = ''
  if (handoffToStatus.value && !list.includes(handoffToStatus.value)) handoffToStatus.value = ''
})

onMounted(() => {
  ticker = window.setInterval(() => {
    now.value = Date.now()
  }, 250)
})

onBeforeUnmount(() => {
  if (ticker) window.clearInterval(ticker)
})

/* ----------------------------- actions ----------------------------- */

async function claim() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  const ttl = clampInt(claimTtl.value, 1, 86400, 60)
  claimTtl.value = ttl
  pending.value = 'claim'
  actionError.value = ''
  try {
    const updated = await apiPost<Task>(`/v1/projects/${enc(projectId)}/tasks/claim`, {
      task_id: t.id,
      lease_ttl_seconds: ttl,
    })
    applyTask(projectId, updated)
    leaseInput.value = updated.lease_id ?? ''
    toastSuccess('Task claimed', `Lease ${shortId(updated.lease_id)} · TTL ${ttl}s`)
    await refreshProject(projectId)
  } catch (err) {
    fail(err, 'Could not claim task')
  } finally {
    pending.value = null
  }
}

async function renew() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  const leaseId = leaseInput.value.trim()
  if (!leaseId) {
    localError('Lease ID is required to renew a lease.')
    return
  }
  const ttl = clampInt(renewTtl.value, 1, 86400, 60)
  renewTtl.value = ttl
  pending.value = 'renew'
  actionError.value = ''
  try {
    const updated = await apiPost<Task>(`/v1/projects/${enc(projectId)}/tasks/${enc(t.id)}/lease/renew`, {
      lease_id: leaseId,
      ttl_seconds: ttl,
    })
    applyTask(projectId, updated)
    leaseInput.value = updated.lease_id ?? leaseId
    toastSuccess('Lease renewed', `${shortId(leaseId)} · TTL ${ttl}s`)
    await refreshProject(projectId)
  } catch (err) {
    fail(err, 'Could not renew lease')
  } finally {
    pending.value = null
  }
}

async function transition() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  const to = transitionTo.value
  if (!to) {
    localError('Choose a target status to transition.')
    return
  }
  const body: Record<string, unknown> = { to_status: to }
  const leaseId = leaseActiveNow.value ? leaseInput.value.trim() : ''
  if (leaseId) body['lease_id'] = leaseId
  if (transitionRationale.value.trim()) body['rationale'] = transitionRationale.value.trim()
  pending.value = 'transition'
  actionError.value = ''
  try {
    const updated = await apiPost<Task>(`/v1/projects/${enc(projectId)}/tasks/${enc(t.id)}/transition`, body)
    applyTask(projectId, updated)
    transitionTo.value = ''
    transitionRationale.value = ''
    toastSuccess(`Status changed to ${statusLabel(updated.status)}`, updated.title)
    await refreshProject(projectId)
  } catch (err) {
    fail(err, 'Could not transition task')
  } finally {
    pending.value = null
  }
}

async function recordHandoff() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  const leaseId = leaseInput.value.trim()
  const summary = handoffSummary.value.trim()
  const evidenceLines = handoffEvidence.value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
  if (!leaseId) {
    localError('Lease ID is required to record a handoff.')
    return
  }
  const outcome = handoffOutcome.value.trim()
  if (!outcome) {
    localError('Outcome is required.')
    return
  }
  if (Array.from(outcome).length > 50) {
    localError('Outcome must be at most 50 characters.')
    return
  }
  if (!summary) {
    localError('Summary is required.')
    return
  }
  if (evidenceLines.length === 0) {
    localError('Add at least one evidence item (one per line).')
    return
  }
  if (handoffComplete.value && !handoffToStatus.value) {
    localError('Select the target status to complete the task.')
    return
  }
  const completing = handoffComplete.value
  const target = handoffToStatus.value
  const body: Record<string, unknown> = {
    lease_id: leaseId,
    outcome,
    summary,
    evidence: evidenceLines,
    complete: completing,
  }
  if (completing) body['to_status'] = target
  pending.value = 'handoff'
  actionError.value = ''
  try {
    await apiPost<Handoff>(`/v1/projects/${enc(projectId)}/tasks/${enc(t.id)}/handoffs`, body)
    handoffSummary.value = ''
    handoffEvidence.value = ''
    handoffComplete.value = false
    handoffToStatus.value = ''
    toastSuccess('Handoff recorded', completing ? `Task completed and moved to ${statusLabel(target)}` : 'Lease remains active')
    await refreshProject(projectId)
    await loadDetail(false)
  } catch (err) {
    fail(err, 'Could not record handoff')
  } finally {
    pending.value = null
  }
}

async function addTimeEntry() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  const raw = typeof timeDuration.value === 'number' ? timeDuration.value : Number(timeDuration.value)
  if (!Number.isFinite(raw) || raw < 1) {
    localError('Duration must be a whole number of seconds (at least 1).')
    return
  }
  const duration = Math.max(1, Math.round(raw))
  const body: Record<string, unknown> = { task_id: t.id, duration_seconds: duration }
  if (timeNotes.value.trim()) body['notes'] = timeNotes.value.trim()
  pending.value = 'time'
  actionError.value = ''
  try {
    const entry = await apiPost<TimeEntry>(`/v1/projects/${enc(projectId)}/time-entries`, body)
    timeDuration.value = 60
    timeNotes.value = ''
    toastSuccess('Time entry added', formatDuration(entry.duration_seconds))
    void ensureStats(projectId, true).catch(() => undefined)
  } catch (err) {
    fail(err, 'Could not add time entry')
  } finally {
    pending.value = null
  }
}

async function startTimer() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  pending.value = 'timer-start'
  actionError.value = ''
  try {
    const entry = await startTimerForTask(projectId, t.id, timerNotes.value)
    timerNotes.value = ''
    toastSuccess('Timer started', `Entry ${shortId(entry.id)} · ${shortId(t.id)}`)
  } catch (err) {
    fail(err, 'Could not start timer')
  } finally {
    pending.value = null
  }
}

async function stopTimer() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  pending.value = 'timer-stop'
  actionError.value = ''
  try {
    const stopped = await stopTimerForTask(projectId, t.id)
    if (stopped) {
      toastSuccess('Timer stopped', `Logged ${formatDuration(stopped.duration_seconds)}`)
    }
    void ensureStats(projectId, true).catch(() => undefined)
  } catch (err) {
    fail(err, 'Could not stop timer')
  } finally {
    pending.value = null
  }
}

function addSubtask() {
  const t = task.value
  if (!t) return
  openAddTask({ parentTaskId: t.id })
}

function openTask(id: string) {
  emit('openTask', id)
}
</script>

<template>
  <SideDrawer
    :open="open"
    :title="task ? shortId(task.id) : 'Task details'"
    :subtitle="task ? `${activeProject?.name ?? 'Project'} · ${shortId(task.project_id)}` : ''"
    width-class="w-full max-w-[600px]"
    @close="emit('close')"
  >
    <!-- Loading skeleton -->
    <div v-if="detailLoading && !task" class="space-y-4 p-5" aria-busy="true">
      <div class="skeleton h-6 w-3/4"></div>
      <div class="skeleton h-3 w-full"></div>
      <div class="skeleton h-3 w-2/3"></div>
      <div class="grid grid-cols-2 gap-3 pt-2">
        <div class="skeleton h-14"></div>
        <div class="skeleton h-14"></div>
        <div class="skeleton h-14"></div>
        <div class="skeleton h-14"></div>
      </div>
      <div class="skeleton h-28"></div>
    </div>

    <!-- Missing / error -->
    <div v-else-if="!task" class="p-5">
      <div v-if="detailError" class="rounded-xl border border-red-500/35 bg-red-500/10 px-4 py-3 text-sm text-red-200" role="alert">
        <p class="font-medium">Could not load task</p>
        <p class="mt-1 text-xs break-words">{{ detailError }}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class="btn btn-secondary btn-sm" @click="retryDetail">Retry</button>
          <button type="button" class="btn btn-ghost btn-sm" @click="emit('close')">Close</button>
        </div>
      </div>
      <div v-else class="rounded-xl border border-dashed border-ink-600 px-4 py-10 text-center">
        <p class="text-sm font-medium text-mist-200">Task not found</p>
        <p class="mt-1 text-xs text-mist-400">The task may have been removed or belongs to another project.</p>
        <button type="button" class="btn btn-secondary btn-sm mt-4" @click="emit('close')">Close</button>
      </div>
    </div>

    <!-- Detail -->
    <div v-else class="pb-10">
      <!-- Title & description -->
      <section class="border-b border-ink-700 px-5 py-4">
        <div class="flex items-start gap-2">
          <h3 class="min-w-0 flex-1 text-lg leading-snug font-semibold break-words text-mist-100">{{ task.title }}</h3>
          <Spinner v-if="detailLoading" :size="14" class="mt-1.5 text-mist-400" />
        </div>
        <p v-if="task.description" class="mt-2 text-[13px] leading-relaxed whitespace-pre-wrap text-mist-300">{{ task.description }}</p>
        <p v-else class="mt-2 text-xs text-mist-400 italic">No description</p>
      </section>

      <!-- Action error banner -->
      <div v-if="actionError" class="mx-5 mt-4 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2.5 text-xs text-red-200" role="alert">
        <Icon name="alertTriangle" :size="15" class="mt-0.5 shrink-0" />
        <span class="min-w-0 flex-1 break-words">{{ actionError }}</span>
        <button type="button" class="shrink-0 rounded p-0.5 text-red-300 hover:bg-red-500/20 hover:text-white" aria-label="Dismiss error" @click="actionError = ''">
          <Icon name="x" :size="13" />
        </button>
      </div>

      <!-- Fields -->
      <section class="border-b border-ink-700 px-5 py-4">
        <h4 class="mb-3 text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Details</h4>
        <dl class="grid grid-cols-2 gap-x-4 gap-y-3.5 text-[13px] sm:grid-cols-3">
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Status</dt>
            <dd><StatusPill :status="task.status" size="sm" /></dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Priority</dt>
            <dd><PriorityBadge :value="task.priority" /></dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Assignee</dt>
            <dd v-if="task.assignee_principal_id" class="flex items-center gap-1.5">
              <Avatar :name="principalName(task.assignee_principal_id)" :seed="task.assignee_principal_id" :size="20" />
              <span class="truncate text-mist-200">{{ principalName(task.assignee_principal_id) }}</span>
            </dd>
            <dd v-else class="text-mist-400">Unassigned</dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Due date</dt>
            <dd class="flex items-center gap-1.5 text-mist-200">
              <Icon name="calendar" :size="14" class="text-mist-400" />
              {{ task.due_at ? formatDate(task.due_at, { withYear: true }) : '—' }}
            </dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Parent task</dt>
            <dd>
              <button
                v-if="task.parent_task_id"
                type="button"
                class="inline-flex max-w-full items-center gap-1 text-left text-brand-400 hover:underline"
                :title="parentTask ? parentTask.title : task.parent_task_id"
                @click="openTask(task.parent_task_id)"
              >
                <Icon name="tasks" :size="13" class="shrink-0" />
                <span class="truncate">{{ parentTask ? parentTask.title : shortId(task.parent_task_id) }}</span>
              </button>
              <span v-else class="text-mist-400">None</span>
            </dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Workflow</dt>
            <dd class="text-mist-200">
              <template v-if="workflow">{{ workflow.name }} · v{{ workflow.version }}</template>
              <template v-else>v{{ task.workflow_version }}<span v-if="workflowEntry?.loading"> · loading…</span></template>
            </dd>
            <p v-if="workflowVersionNote" class="mt-1 text-[11px] leading-snug text-amber-300/90">{{ workflowVersionNote }}</p>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Attempts</dt>
            <dd class="text-mist-200 tabular-nums">{{ task.attempts }}</dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Created by</dt>
            <dd class="truncate text-mist-200">{{ principalName(task.created_by) }}</dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Created</dt>
            <dd class="text-mist-200">{{ formatDateTime(task.created_at) }}</dd>
          </div>
          <div>
            <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Updated</dt>
            <dd class="text-mist-200">{{ formatDateTime(task.updated_at) }}</dd>
          </div>
        </dl>
        <div class="mt-3 flex items-center gap-1.5 text-[11px] text-mist-400">
          <span class="font-semibold tracking-wider uppercase">Task ID</span>
          <code class="rounded bg-ink-900 px-1.5 py-0.5 font-mono text-[11px] break-all text-mist-300">{{ task.id }}</code>
        </div>
      </section>

      <!-- Lease & claim -->
      <section class="border-b border-ink-700 px-5 py-4">
        <div class="mb-3 flex flex-wrap items-center gap-2">
          <h4 class="flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
            <Icon name="key" :size="15" class="text-brand-400" /> Lease &amp; claim
          </h4>
          <span
            class="chip"
            :class="
              leaseActiveNow
                ? 'bg-emerald-500/15 text-emerald-300 ring-1 ring-emerald-500/30'
                : task.lease_id
                  ? 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
                  : 'bg-ink-700/70 text-mist-400 ring-1 ring-ink-600'
            "
          >
            {{ leaseActiveNow ? 'Active lease' : task.lease_id ? 'Expired lease' : 'No lease' }}
          </span>
        </div>

        <dl v-if="task.lease_id" class="mb-4 grid grid-cols-1 gap-x-4 gap-y-2.5 rounded-lg border border-ink-700 bg-ink-900/60 px-3 py-2.5 text-xs sm:grid-cols-3">
          <div class="min-w-0">
            <dt class="mb-0.5 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Lease ID</dt>
            <dd class="font-mono text-[11px] break-all text-mist-200">{{ task.lease_id }}</dd>
          </div>
          <div class="min-w-0">
            <dt class="mb-0.5 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Owner</dt>
            <dd class="truncate text-mist-200">{{ principalName(task.lease_owner) }}</dd>
          </div>
          <div class="min-w-0">
            <dt class="mb-0.5 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Expires</dt>
            <dd class="text-mist-200">
              {{ formatDateTime(task.lease_expires_at) }}
              <span class="mt-0.5 block text-[11px]" :class="leaseActiveNow ? 'text-emerald-300' : 'text-amber-300'">
                {{ leaseRemaining }}
              </span>
            </dd>
          </div>
        </dl>

        <div class="space-y-3">
          <div class="rounded-lg border border-ink-700 bg-ink-900/40 p-3">
            <div class="flex flex-wrap items-end gap-2">
              <div class="w-36">
                <label for="drawer-claim-ttl" class="label">Lease TTL (seconds)</label>
                <input
                  id="drawer-claim-ttl"
                  v-model="claimTtl"
                  type="number"
                  min="1"
                  max="86400"
                  step="1"
                  class="input input-sm"
                  :disabled="busy"
                />
              </div>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="busy || leaseActiveNow"
                :title="leaseActiveNow ? 'An active lease already exists. Renew it or wait for expiry.' : 'Claim this task with a lease'"
                @click="claim"
              >
                <Spinner v-if="pending === 'claim'" :size="13" />
                <Icon v-else name="key" :size="13" />
                Claim Task
              </button>
            </div>
            <p class="mt-2 text-[11px] text-mist-400">
              {{
                leaseActiveNow
                  ? 'This task already has an active lease. Renew it or wait for it to expire before claiming again.'
                  : 'Claiming generates a new lease owned by you and increments attempts.'
              }}
            </p>
          </div>

          <div class="rounded-lg border border-ink-700 bg-ink-900/40 p-3">
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_120px_auto] sm:items-end">
              <div class="min-w-0">
                <label for="drawer-renew-lease" class="label">Lease ID</label>
                <input
                  id="drawer-renew-lease"
                  v-model="leaseInput"
                  type="text"
                  class="input input-sm font-mono text-[11px]"
                  placeholder="lse_…"
                  autocomplete="off"
                  spellcheck="false"
                  :disabled="busy"
                />
              </div>
              <div>
                <label for="drawer-renew-ttl" class="label">New TTL (s)</label>
                <input
                  id="drawer-renew-ttl"
                  v-model="renewTtl"
                  type="number"
                  min="1"
                  max="86400"
                  step="1"
                  class="input input-sm"
                  :disabled="busy"
                />
              </div>
              <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="renew">
                <Spinner v-if="pending === 'renew'" :size="13" />
                <Icon v-else name="refresh" :size="13" />
                Renew Lease
              </button>
            </div>
            <p class="mt-2 text-[11px] text-mist-400">Lease ID is prefilled and kept in sync with the task's lease.</p>
          </div>
        </div>
      </section>

      <!-- Transition -->
      <section class="border-b border-ink-700 px-5 py-4">
        <h4 class="mb-3 flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
          <Icon name="arrowRight" :size="15" class="text-brand-400" /> Transition status
        </h4>
        <div v-if="allowed.length === 0" class="rounded-lg border border-dashed border-ink-600 px-3 py-3 text-xs text-mist-400">
          No outgoing transitions from status “{{ statusLabel(task.status) }}”.
        </div>
        <div v-else class="space-y-2.5">
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div>
              <label for="drawer-transition-to" class="label">Move to status</label>
              <select id="drawer-transition-to" v-model="transitionTo" class="input input-sm" :disabled="busy">
                <option value="" disabled>Choose next status…</option>
                <option v-for="s in allowed" :key="s" :value="s">{{ statusLabel(s) }}</option>
              </select>
            </div>
            <div>
              <label for="drawer-transition-rationale" class="label">Rationale <span class="normal-case opacity-60">(optional)</span></label>
              <input
                id="drawer-transition-rationale"
                v-model="transitionRationale"
                type="text"
                class="input input-sm"
                placeholder="Why is this moving?"
                maxlength="5000"
                :disabled="busy"
              />
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-3">
            <button type="button" class="btn btn-primary btn-sm" :disabled="busy || !transitionTo" @click="transition">
              <Spinner v-if="pending === 'transition'" :size="13" />
              <Icon v-else name="send" :size="13" />
              Transition
            </button>
            <p class="text-[11px] text-mist-400">
              <template v-if="leaseActiveNow">
                Fenced by active lease <code class="font-mono text-mist-300">{{ shortId(leaseInput.trim()) }}</code>.
              </template>
              <template v-else>No active lease — the transition is sent unfenced.</template>
            </p>
          </div>
        </div>
      </section>

      <!-- Handoff -->
      <section class="border-b border-ink-700 px-5 py-4">
        <h4 class="mb-3 flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
          <Icon name="send" :size="15" class="text-brand-400" /> Record handoff
        </h4>
        <form class="space-y-3" @submit.prevent="recordHandoff">
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_130px]">
            <div class="min-w-0">
              <label for="drawer-handoff-lease" class="label">Lease ID</label>
              <input
                id="drawer-handoff-lease"
                v-model="leaseInput"
                type="text"
                class="input input-sm font-mono text-[11px]"
                placeholder="lse_…"
                autocomplete="off"
                spellcheck="false"
                :disabled="busy"
              />
            </div>
            <div>
              <label for="drawer-handoff-outcome" class="label">Outcome</label>
              <input
                id="drawer-handoff-outcome"
                v-model="handoffOutcome"
                type="text"
                class="input input-sm"
                list="drawer-handoff-outcome-options"
                maxlength="50"
                placeholder="PASS"
                autocomplete="off"
                :disabled="busy"
              />
              <datalist id="drawer-handoff-outcome-options">
                <option value="PASS"></option>
                <option value="FAIL"></option>
              </datalist>
            </div>
          </div>
          <div>
            <label for="drawer-handoff-summary" class="label">Summary</label>
            <textarea
              id="drawer-handoff-summary"
              v-model="handoffSummary"
              class="input input-sm min-h-[60px] resize-y"
              rows="2"
              placeholder="What was done, what remains, and what the next owner needs to know…"
              :disabled="busy"
            ></textarea>
          </div>
          <div>
            <label for="drawer-handoff-evidence" class="label">Evidence <span class="normal-case opacity-60">(one item per line)</span></label>
            <textarea
              id="drawer-handoff-evidence"
              v-model="handoffEvidence"
              class="input input-sm min-h-[64px] resize-y font-mono text-[12px]"
              rows="3"
              placeholder="bun run build passed&#10;commit 12827fc&#10;artifact link or test output"
              :disabled="busy"
            ></textarea>
          </div>
          <label class="flex cursor-pointer items-center gap-2 text-xs text-mist-200">
            <input
              v-model="handoffComplete"
              type="checkbox"
              class="h-4 w-4 rounded border-ink-500 bg-ink-900 accent-[#7b68ee]"
              :disabled="busy"
            />
            Complete task and move to another status
          </label>
          <div v-if="handoffComplete" class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div>
              <label for="drawer-handoff-to" class="label">Target status</label>
              <select id="drawer-handoff-to" v-model="handoffToStatus" class="input input-sm" :disabled="busy || allowed.length === 0">
                <option value="" disabled>{{ allowed.length ? 'Choose target status…' : 'No transitions available' }}</option>
                <option v-for="s in allowed" :key="s" :value="s">{{ statusLabel(s) }}</option>
              </select>
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button type="submit" class="btn btn-primary btn-sm" :disabled="busy">
              <Spinner v-if="pending === 'handoff'" :size="13" />
              <Icon v-else name="check" :size="13" />
              Record handoff
            </button>
            <span class="text-[11px] text-mist-400">Recording a handoff without completion keeps the lease active.</span>
          </div>
        </form>
      </section>

      <!-- Time -->
      <section class="border-b border-ink-700 px-5 py-4">
        <h4 class="mb-3 flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
          <Icon name="clock" :size="15" class="text-brand-400" /> Time tracking
        </h4>

        <form class="mb-4 rounded-lg border border-ink-700 bg-ink-900/40 p-3" @submit.prevent="addTimeEntry">
          <p class="mb-2 text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Add time entry</p>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-[120px_minmax(0,1fr)_auto] sm:items-end">
            <div>
              <label for="drawer-time-duration" class="label">Duration (s)</label>
              <input
                id="drawer-time-duration"
                v-model="timeDuration"
                type="number"
                min="1"
                step="1"
                class="input input-sm"
                :disabled="busy"
              />
            </div>
            <div class="min-w-0">
              <label for="drawer-time-notes" class="label">Notes <span class="normal-case opacity-60">(optional)</span></label>
              <input
                id="drawer-time-notes"
                v-model="timeNotes"
                type="text"
                class="input input-sm"
                placeholder="What did you work on?"
                :disabled="busy"
              />
            </div>
            <button type="submit" class="btn btn-secondary btn-sm" :disabled="busy">
              <Spinner v-if="pending === 'time'" :size="13" />
              <Icon v-else name="plus" :size="13" />
              Add time entry
            </button>
          </div>
        </form>

        <div v-if="activeTimer" class="rounded-lg border border-emerald-500/35 bg-emerald-500/[0.06] p-3">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="min-w-0">
              <p class="flex items-center gap-2 text-xs font-semibold text-emerald-300">
                <span class="relative flex h-2 w-2">
                  <span class="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-400 opacity-70"></span>
                  <span class="relative inline-flex h-2 w-2 rounded-full bg-emerald-400"></span>
                </span>
                Timer running
              </p>
              <p class="mt-1 font-mono text-xl font-semibold text-mist-100 tabular-nums">{{ timerElapsed }}</p>
              <p class="mt-1 text-[11px] text-mist-400">
                Entry <code class="font-mono">{{ shortId(activeTimer.id) }}</code> · started {{ formatDateTime(activeTimer.started_at) }}
                <span v-if="activeTimer.notes"> · {{ activeTimer.notes }}</span>
              </p>
            </div>
            <button type="button" class="btn btn-danger btn-sm" :disabled="busy" @click="stopTimer">
              <Spinner v-if="pending === 'timer-stop'" :size="13" />
              <Icon v-else name="timer" :size="13" />
              Stop timer
            </button>
          </div>
        </div>
        <div v-else class="rounded-lg border border-ink-700 bg-ink-900/40 p-3">
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-end">
            <div class="min-w-0">
              <label for="drawer-timer-notes" class="label">Timer notes <span class="normal-case opacity-60">(optional)</span></label>
              <input
                id="drawer-timer-notes"
                v-model="timerNotes"
                type="text"
                class="input input-sm"
                placeholder="Starting work on…"
                :disabled="busy"
              />
            </div>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="startTimer">
              <Spinner v-if="pending === 'timer-start'" :size="13" />
              <Icon v-else name="play" :size="13" />
              Start timer
            </button>
          </div>
          <p class="mt-2 text-[11px] text-mist-400">A running timer entry is created immediately and closed when you stop it.</p>
        </div>
      </section>

      <!-- Subtasks -->
      <section class="px-5 py-4">
        <div class="mb-3 flex items-center justify-between gap-2">
          <h4 class="flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
            <Icon name="tasks" :size="15" class="text-brand-400" /> Subtasks
            <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">{{ children.length }}</span>
          </h4>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="addSubtask">
            <Icon name="plus" :size="13" /> Add subtask
          </button>
        </div>
        <div v-if="children.length === 0" class="rounded-lg border border-dashed border-ink-600 px-3 py-4 text-center text-xs text-mist-400">
          No subtasks yet. Break this task down with a subtask.
        </div>
        <ul v-else class="space-y-1.5">
          <li v-for="child in children" :key="child.id">
            <button
              type="button"
              class="flex w-full items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-2.5 py-2 text-left transition-colors hover:border-ink-600 hover:bg-ink-750/70"
              :title="`Open subtask: ${child.title}`"
              @click="openTask(child.id)"
            >
              <StatusPill :status="child.status" size="xs" class="shrink-0" />
              <span class="min-w-0 flex-1 truncate text-[13px] text-mist-200">{{ child.title }}</span>
              <PriorityBadge :value="child.priority" icon-only :size="13" />
              <Avatar
                v-if="child.assignee_principal_id"
                :name="principalName(child.assignee_principal_id)"
                :seed="child.assignee_principal_id"
                :size="20"
              />
              <Icon name="chevronRight" :size="14" class="text-mist-400" />
            </button>
          </li>
        </ul>
      </section>
    </div>
  </SideDrawer>
</template>
