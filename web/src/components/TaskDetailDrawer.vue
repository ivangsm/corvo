<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import InlineTaskComposer from './InlineTaskComposer.vue'
import MarkdownContent from './MarkdownContent.vue'
import PriorityBadge from './PriorityBadge.vue'
import SideDrawer from './SideDrawer.vue'
import Spinner from './Spinner.vue'
import StatusPill from './StatusPill.vue'
import TagManagerModal from './TagManagerModal.vue'
import { apiGet, apiPost, errorDetail, errorText } from '../lib/api'
import {
  clampInt,
  formatDateTime,
  formatDuration,
  leaseCountdown,
  orderedStatuses,
  parseDate,
  priorityInfo,
  shortId,
  statusLabel,
  tagChipStyle,
} from '../lib/format'
import {
  activeProject,
  activeProjectId,
  activeTimers,
  applyTask,
  ensureProjectTags,
  ensureStats,
  ensureWorkflow,
  principalName,
  principals,
  refreshProject,
  startTimerForTask,
  stopTimerForTask,
  tagsCache,
  tasksCache,
  workflowCache,
} from '../lib/store'
import { createTaskInProject, moveTaskToStatus, updateTaskInProject } from '../lib/taskActions'
import type { UpdateTaskPayload } from '../lib/taskActions'
import { toastError, toastSuccess, toastWarning } from '../lib/toast'
import type { Handoff, Task, TaskActivity, TaskComment, TimeEntry } from '../lib/types'

const props = defineProps<{ taskId: string | null }>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'openTask', taskId: string): void }>()

const enc = encodeURIComponent

const detailLoading = ref(false)
const detailError = ref('')
const actionError = ref('')
const pending = ref<string | null>(null)
const activeTab = ref<'task' | 'technical'>('task')
const openMenu = ref<'status' | 'assignee' | 'priority' | null>(null)

/* Task tab inline editors */
const editingTitle = ref(false)
const titleDraft = ref('')
const titleInput = ref<HTMLInputElement | null>(null)
const editingDescription = ref(false)
const descriptionDraft = ref('')
const descriptionInput = ref<HTMLTextAreaElement | null>(null)
const estimateSeconds = ref<number | string>('')
const sprintPoints = ref<number | string>('')
const collapseEmpty = ref(false)
const tagPickerOpen = ref(false)
const tagManagerOpen = ref(false)
const addingSubtask = ref(false)
const subtaskPending = ref(false)
const subtaskError = ref('')

/* Technical tab */
const leaseInput = ref('')
const claimTtl = ref<number | string>(60)
const renewTtl = ref<number | string>(60)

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

/* Time entries + comments/activity */
const timeEntries = ref<TimeEntry[]>([])
const comments = ref<TaskComment[]>([])
const activity = ref<TaskActivity[]>([])
const feedLoading = ref(false)
const feedError = ref('')
const newComment = ref('')
const commentPending = ref(false)

const open = computed(() => !!props.taskId)
const pid = computed(() => activeProjectId.value)
const tasks = computed<Task[]>(() => (pid.value ? (tasksCache[pid.value]?.tasks ?? []) : []))
const task = computed<Task | null>(() =>
  props.taskId ? (tasks.value.find((t) => t.id === props.taskId) ?? null) : null,
)
const workflow = computed(() => (pid.value ? (workflowCache[pid.value]?.workflow ?? null) : null))
const workflowEntry = computed(() => (pid.value ? workflowCache[pid.value] : undefined))
const leaseActiveNow = computed(() => {
  const tick = now.value
  const t = task.value
  if (!t?.lease_id || !t.lease_expires_at) return false
  const d = new Date(t.lease_expires_at).getTime()
  return Number.isFinite(d) && d > tick
})
const leaseRemaining = computed(() => {
  void now.value
  return task.value ? leaseCountdown(task.value.lease_expires_at) : ''
})
const children = computed<Task[]>(() => {
  const t = task.value
  if (!t) return []
  return tasks.value
    .filter((c) => c.parent_task_id === t.id)
    .slice()
    .sort((a, b) => {
      const pa = a.position ?? 0
      const pb = b.position ?? 0
      if (pa !== pb) return pa - pb
      return (a.created_at ?? '').localeCompare(b.created_at ?? '')
    })
})
const parentTask = computed<Task | null>(() => {
  const t = task.value
  if (!t?.parent_task_id) return null
  return tasks.value.find((p) => p.id === t.parent_task_id) ?? null
})
const activeTimer = computed<TimeEntry | null>(() => (task.value ? (activeTimers[task.value.id] ?? null) : null))
const descriptionText = computed(() => (task.value?.description ?? '').replace(/[\u2028\u2029]/g, '\n'))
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
const allowed = computed(() => {
  const status = task.value?.status ?? ''
  const transitions = workflow.value?.definition.transitions ?? []
  return transitions.filter((tr) => tr.from === status).map((tr) => tr.to)
})

const statusOptions = computed(() => orderedStatuses(workflow.value, tasks.value))

const priorityOptions = [4, 3, 2, 1, 0].map((value) => priorityInfo(value))

const assigneeOptions = computed(() => principals.value.filter((p) => p.status !== 'revoked'))

const trackedSeconds = computed(() => {
  let total = 0
  for (const entry of timeEntries.value) {
    total += Math.max(0, entry.duration_seconds || 0)
  }
  const active = activeTimer.value
  if (active) {
    // The running entry is also returned with duration 0; add live elapsed time.
    total += Math.max(0, secondsSince(active.started_at, now.value))
  }
  return Math.round(total)
})

const remainingSeconds = computed(() => {
  const estimate = task.value?.time_estimate_seconds ?? 0
  if (!estimate) return null
  return Math.max(0, estimate - trackedSeconds.value)
})

const hasStartDate = computed(() => !!task.value?.start_date)
const hasDueDate = computed(() => !!task.value?.due_at)
const hasTimeEstimate = computed(() => (task.value?.time_estimate_seconds ?? 0) > 0)
const hasTimeRemaining = computed(() => remainingSeconds.value !== null)
const hasSprintPoints = computed(() => (task.value?.sprint_points ?? 0) > 0)
const taskTags = computed<string[]>(() => task.value?.tags ?? [])
const projectTags = computed(() => (pid.value ? (tagsCache[pid.value]?.tags ?? []) : []))
const availableTags = computed(() => projectTags.value.filter((tag) => !taskTags.value.includes(tag.name)))

interface FeedItem {
  id: string
  kind: 'comment' | 'activity'
  authorId: string
  createdAt: string
  body?: string
  text?: string
  icon?: string
}

const feedItems = computed<FeedItem[]>(() => {
  const items: FeedItem[] = []
  for (const comment of comments.value) {
    items.push({
      id: 'comment:' + comment.id,
      kind: 'comment',
      authorId: comment.author_principal_id,
      createdAt: comment.created_at,
      body: comment.body,
    })
  }
  for (const event of activity.value) {
    items.push({
      id: 'activity:' + event.id,
      kind: 'activity',
      authorId: event.actor_principal_id,
      createdAt: event.created_at,
      text: describeActivity(event),
      icon: activityIcon(event.action),
    })
  }
  return items.sort((a, b) => (a.createdAt ?? '').localeCompare(b.createdAt ?? ''))
})

const feedSections = computed(() => {
  const sections: Array<{ label: string; items: FeedItem[] }> = []
  for (const item of feedItems.value) {
    const date = parseDate(item.createdAt)
    const label = date
      ? date.toLocaleDateString(undefined, { weekday: 'long', month: 'long', day: 'numeric' })
      : 'Unknown date'
    let section = sections[sections.length - 1]
    if (!section || section.label !== label) {
      section = { label, items: [] }
      sections.push(section)
    }
    section.items.push(item)
  }
  return sections
})

const FIELD_LABELS: Record<string, string> = {
  title: 'title',
  description: 'description',
  priority: 'priority',
  assignee_principal_id: 'assignee',
  due_at: 'due date',
  start_date: 'start date',
  time_estimate_seconds: 'time estimate',
  sprint_points: 'sprint points',
  tags: 'tags',
}

function describeActivity(event: TaskActivity): string {
  let meta: Record<string, unknown> = {}
  try {
    const parsed = JSON.parse(event.metadata_json || '{}') as unknown
    if (parsed && typeof parsed === 'object') meta = parsed as Record<string, unknown>
  } catch {
    meta = {}
  }
  switch (event.action) {
    case 'task.create':
      return 'created this task'
    case 'task.update': {
      const fields = Array.isArray(meta['changed_fields'])
        ? (meta['changed_fields'] as unknown[]).filter((x): x is string => typeof x === 'string')
        : []
      const labels = fields.map((f) => FIELD_LABELS[f] ?? f.replace(/_/g, ' '))
      return labels.length ? `updated ${labels.join(', ')}` : 'updated this task'
    }
    case 'task.transition': {
      const from = typeof meta['from_status'] === 'string' ? meta['from_status'] : ''
      const to = typeof meta['to_status'] === 'string' ? meta['to_status'] : ''
      if (from && to) return `changed status from ${statusLabel(from)} to ${statusLabel(to)}`
      return 'changed the status'
    }
    case 'task.claim':
      return 'claimed this task'
    case 'task.lease.renew':
      return 'renewed the lease'
    default:
      return event.action.replace(/[._]/g, ' ')
  }
}

function activityIcon(action: string): string {
  switch (action) {
    case 'task.create':
      return 'plus'
    case 'task.transition':
      return 'arrowRight'
    case 'task.claim':
    case 'task.lease.renew':
      return 'key'
    default:
      return 'edit'
  }
}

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

function toDateInput(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return ''
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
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

async function loadTimeEntries() {
  const projectId = pid.value
  const id = props.taskId
  if (!projectId || !id) return
  try {
    const res = await apiGet<{ time_entries?: TimeEntry[] }>(
      `/v1/projects/${enc(projectId)}/tasks/${enc(id)}/time-entries`,
    )
    timeEntries.value = Array.isArray(res?.time_entries) ? res.time_entries : []
  } catch {
    timeEntries.value = []
  }
}

async function loadFeed() {
  const projectId = pid.value
  const id = props.taskId
  if (!projectId || !id) return
  feedLoading.value = true
  feedError.value = ''
  try {
    const [commentsRes, activityRes] = await Promise.allSettled([
      apiGet<{ comments?: TaskComment[] }>(`/v1/projects/${enc(projectId)}/tasks/${enc(id)}/comments`),
      apiGet<{ activity?: TaskActivity[] }>(`/v1/projects/${enc(projectId)}/tasks/${enc(id)}/activity`),
    ])
    if (commentsRes.status === 'fulfilled') comments.value = commentsRes.value?.comments ?? []
    if (activityRes.status === 'fulfilled') activity.value = activityRes.value?.activity ?? []
    if (commentsRes.status === 'rejected' && activityRes.status === 'rejected') {
      feedError.value = errorText(commentsRes.reason, 'Could not load comments and activity')
    }
  } finally {
    feedLoading.value = false
  }
}

function retryDetail() {
  void loadDetail(true)
}

function syncDrafts() {
  const t = task.value
  titleDraft.value = t?.title ?? ''
  descriptionDraft.value = (t?.description ?? '').replace(/[\u2028\u2029]/g, '\n')
  estimateSeconds.value = t?.time_estimate_seconds ? Math.round(t.time_estimate_seconds / 60) : ''
  sprintPoints.value = t?.sprint_points ? t.sprint_points : ''
}

function closeMenus() {
  openMenu.value = null
  tagPickerOpen.value = false
}

watch(
  () => props.taskId,
  (id) => {
    actionError.value = ''
    detailError.value = ''
    activeTab.value = 'task'
    openMenu.value = null
    tagPickerOpen.value = false
    tagManagerOpen.value = false
    editingTitle.value = false
    editingDescription.value = false
    addingSubtask.value = false
    subtaskError.value = ''
    leaseInput.value = ''
    handoffOutcome.value = 'PASS'
    handoffSummary.value = ''
    handoffEvidence.value = ''
    handoffComplete.value = false
    handoffToStatus.value = ''
    timeDuration.value = 60
    timeNotes.value = ''
    timerNotes.value = ''
    newComment.value = ''
    comments.value = []
    activity.value = []
    timeEntries.value = []
    if (id && pid.value) {
      void ensureWorkflow(pid.value).catch(() => undefined)
      void ensureProjectTags(pid.value).catch(() => undefined)
      void loadDetail(true)
      void loadTimeEntries()
      void loadFeed()
    }
  },
  { immediate: true },
)

watch(
  task,
  (t) => {
    if (!t) return
    titleDraft.value = t.title
    if (!editingDescription.value) descriptionDraft.value = (t.description ?? '').replace(/[\u2028\u2029]/g, '\n')
    estimateSeconds.value = t.time_estimate_seconds ? Math.round(t.time_estimate_seconds / 60) : ''
    sprintPoints.value = t.sprint_points ? t.sprint_points : ''
  },
  { immediate: true },
)

watch(pid, (projectId) => {
  if (projectId && props.taskId) {
    void ensureWorkflow(projectId).catch(() => undefined)
    void ensureProjectTags(projectId).catch(() => undefined)
    void loadDetail(true)
    void loadTimeEntries()
    void loadFeed()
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
    handoffComplete.value = false
    handoffToStatus.value = ''
  },
)

watch(allowed, (list) => {
  if (handoffToStatus.value && !list.includes(handoffToStatus.value)) handoffToStatus.value = ''
})

onMounted(() => {
  ticker = window.setInterval(() => {
    now.value = Date.now()
  }, 250)
  document.addEventListener('click', closeMenus)
})

onBeforeUnmount(() => {
  if (ticker) window.clearInterval(ticker)
  document.removeEventListener('click', closeMenus)
})

/* ----------------------------- task edits ----------------------------- */

async function patchTask(payload: UpdateTaskPayload, field: string, success?: string): Promise<boolean> {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return false
  pending.value = field
  actionError.value = ''
  try {
    const updated = await updateTaskInProject(projectId, t.id, payload)
    if (success) toastSuccess(success, updated.title)
    await loadFeed()
    return true
  } catch (err) {
    fail(err, `Could not update ${FIELD_LABELS[field] ?? field}`)
    return false
  } finally {
    pending.value = null
  }
}

function startTitleEdit() {
  if (busy.value || !task.value) return
  titleDraft.value = task.value.title
  editingTitle.value = true
  nextTick(() => {
    titleInput.value?.focus()
    titleInput.value?.select()
  })
}

async function saveTitle() {
  const t = task.value
  if (!t || busy.value) return
  const clean = titleDraft.value.trim()
  if (!clean) {
    localError('Task title is required.')
    titleDraft.value = t.title
    editingTitle.value = false
    return
  }
  if (clean === t.title) {
    editingTitle.value = false
    return
  }
  const ok = await patchTask({ title: clean }, 'title', 'Title updated')
  if (ok) editingTitle.value = false
}

function cancelTitle() {
  titleDraft.value = task.value?.title ?? ''
  editingTitle.value = false
}

function startDescriptionEdit() {
  if (busy.value || !task.value) return
  descriptionDraft.value = (task.value.description ?? '').replace(/[\u2028\u2029]/g, '\n')
  editingDescription.value = true
  nextTick(() => descriptionInput.value?.focus())
}

async function saveDescription() {
  if (!task.value || busy.value) return
  const ok = await patchTask({ description: descriptionDraft.value }, 'description', 'Description updated')
  if (ok) editingDescription.value = false
}

function cancelDescription() {
  descriptionDraft.value = (task.value?.description ?? '').replace(/[\u2028\u2029]/g, '\n')
  editingDescription.value = false
}

function canReachStatus(target: string): boolean {
  const t = task.value
  if (!t) return false
  if (target === t.status) return true
  const transitions = workflow.value?.definition.transitions ?? []
  if (!transitions.length) return false
  const seen = new Set<string>([t.status])
  const queue = [t.status]
  while (queue.length) {
    const cur = queue.shift()!
    for (const tr of transitions) {
      if (tr.from !== cur || seen.has(tr.to)) continue
      if (tr.to === target) return true
      seen.add(tr.to)
      queue.push(tr.to)
    }
  }
  return false
}

async function changeStatus(statusName: string) {
  closeMenus()
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value || statusName === t.status) return
  if (!canReachStatus(statusName)) {
    localError(`No allowed transition path from "${statusLabel(t.status)}" to "${statusLabel(statusName)}".`)
    return
  }
  pending.value = 'status'
  actionError.value = ''
  try {
    const result = await moveTaskToStatus(projectId, t, statusName)
    if (result.transitionError) {
      fail(result.transitionError, 'Could not change status')
    } else if (result.moved) {
      toastSuccess(`Status changed to ${statusLabel(result.task.status)}`, result.task.title)
      await refreshProject(projectId)
      await loadFeed()
    }
  } catch (err) {
    fail(err, 'Could not change status')
  } finally {
    pending.value = null
  }
}

function changeAssignee(principalId: string) {
  closeMenus()
  void patchTask({ assignee_principal_id: principalId }, 'assignee_principal_id', principalId ? 'Assignee updated' : 'Assignee cleared')
}

function changePriority(value: number) {
  closeMenus()
  void patchTask({ priority: value }, 'priority', 'Priority updated')
}

function onDateChange(field: 'due_at' | 'start_date', event: Event) {
  const raw = (event.target as HTMLInputElement).value
  if (!raw) {
    void patchTask({ [field]: '' }, field, 'Date cleared')
    return
  }
  const date = new Date(raw + 'T12:00:00')
  void patchTask({ [field]: date.toISOString() }, field, 'Date updated')
}

function clearDate(field: 'due_at' | 'start_date') {
  void patchTask({ [field]: '' }, field, 'Date cleared')
}

function onEstimateChange(event: Event) {
  const raw = (event.target as HTMLInputElement).value.trim()
  const minutes = raw === '' ? 0 : Number(raw)
  if (!Number.isFinite(minutes) || minutes < 0) {
    localError('Time estimate must be a non-negative number of minutes.')
    estimateSeconds.value = task.value?.time_estimate_seconds ? Math.round(task.value.time_estimate_seconds / 60) : ''
    return
  }
  const seconds = Math.round(minutes * 60)
  void patchTask({ time_estimate_seconds: seconds }, 'time_estimate_seconds', 'Time estimate updated')
}

function onSprintPointsChange(event: Event) {
  const raw = (event.target as HTMLInputElement).value.trim()
  const points = raw === '' ? 0 : Number(raw)
  if (!Number.isFinite(points) || points < 0) {
    localError('Sprint points must be a non-negative number.')
    sprintPoints.value = task.value?.sprint_points ? task.value.sprint_points : ''
    return
  }
  void patchTask({ sprint_points: Math.round(points) }, 'sprint_points', 'Sprint points updated')
}

function addCatalogTag(name: string) {
  const t = task.value
  if (!t || busy.value) return
  tagPickerOpen.value = false
  const current = t.tags ?? []
  if (current.includes(name)) return
  void patchTask({ tags: [...current, name] }, 'tags', 'Tags updated')
}

function removeTag(tag: string) {
  const t = task.value
  if (!t || busy.value) return
  void patchTask({ tags: (t.tags ?? []).filter((x) => x !== tag) }, 'tags', 'Tags updated')
}

function openTagManager() {
  tagPickerOpen.value = false
  tagManagerOpen.value = true
}

async function submitDetailSubtask(title: string) {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || subtaskPending.value) return
  subtaskPending.value = true
  subtaskError.value = ''
  try {
    const result = await createTaskInProject(
      projectId,
      { title, parent_task_id: t.id },
      t.status,
    )
    if (result.transitionError) {
      toastWarning(
        `Subtask created in ${statusLabel(result.task.status)} — could not move to ${statusLabel(t.status)}`,
        result.transitionError,
      )
    } else {
      toastSuccess('Subtask created', `“${result.task.title}”`)
    }
    await refreshProject(projectId)
    await loadFeed()
    await loadDetail(false)
    addingSubtask.value = false
  } catch (err) {
    subtaskError.value = errorText(err, 'Could not create subtask')
    toastError(subtaskError.value, errorDetail(err))
  } finally {
    subtaskPending.value = false
  }
}

/* ----------------------------- feed ----------------------------- */

async function submitComment() {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || commentPending.value) return
  const body = newComment.value.trim()
  if (!body) return
  commentPending.value = true
  actionError.value = ''
  try {
    const created = await apiPost<TaskComment>(
      `/v1/projects/${enc(projectId)}/tasks/${enc(t.id)}/comments`,
      { body },
    )
    comments.value = [...comments.value, created]
    newComment.value = ''
    await loadFeed()
  } catch (err) {
    fail(err, 'Could not post comment')
  } finally {
    commentPending.value = false
  }
}

/* ----------------------------- technical actions ----------------------------- */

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
    await loadFeed()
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
    await loadFeed()
  } catch (err) {
    fail(err, 'Could not renew lease')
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
    await loadFeed()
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
    await loadTimeEntries()
  } catch (err) {
    fail(err, 'Could not add time entry')
  } finally {
    pending.value = null
  }
}

async function startTimer(notesOverride?: string) {
  const projectId = pid.value
  const t = task.value
  if (!projectId || !t || busy.value) return
  pending.value = 'timer-start'
  actionError.value = ''
  try {
    const notes = notesOverride !== undefined ? notesOverride : timerNotes.value
    const entry = await startTimerForTask(projectId, t.id, notes)
    if (notesOverride === undefined) timerNotes.value = ''
    toastSuccess('Timer started', `Entry ${shortId(entry.id)} · ${shortId(t.id)}`)
    await loadTimeEntries()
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
    await loadTimeEntries()
  } catch (err) {
    fail(err, 'Could not stop timer')
  } finally {
    pending.value = null
  }
}

function openTask(id: string) {
  emit('openTask', id)
}

function openSubtaskAdd() {
  addingSubtask.value = !addingSubtask.value
  subtaskError.value = ''
}
</script>

<template>
  <SideDrawer
    :open="open"
    :title="task ? 'Task' : 'Task details'"
    :subtitle="task ? `${activeProject?.name ?? 'Project'} · ${shortId(task.id)}` : ''"
    width-class="w-full max-w-[1120px]"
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

    <!-- Detail: main task column + comments/activity column -->
    <div v-else class="flex min-h-full flex-col md:flex-row">
      <div class="min-w-0 flex-1">
        <!-- Tabs -->
        <div class="sticky top-0 z-20 flex items-center gap-1 border-b border-ink-700 bg-ink-850/95 px-5 pt-3 backdrop-blur">
          <button
            type="button"
            class="rounded-t-lg border-b-2 px-3 py-2 text-xs font-semibold transition-colors"
            :class="activeTab === 'task' ? 'border-brand-400 text-mist-100' : 'border-transparent text-mist-400 hover:text-mist-200'"
            :aria-selected="activeTab === 'task'"
            role="tab"
            @click="activeTab = 'task'"
          >
            Task
          </button>
          <button
            type="button"
            class="rounded-t-lg border-b-2 px-3 py-2 text-xs font-semibold transition-colors"
            :class="activeTab === 'technical' ? 'border-brand-400 text-mist-100' : 'border-transparent text-mist-400 hover:text-mist-200'"
            :aria-selected="activeTab === 'technical'"
            role="tab"
            @click="activeTab = 'technical'"
          >
            Technical
          </button>
          <span class="min-w-0 flex-1"></span>
          <Spinner v-if="detailLoading" :size="14" class="mb-2 text-mist-400" />
        </div>

        <!-- Action error banner -->
        <div v-if="actionError" class="mx-5 mt-4 flex items-start gap-2 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2.5 text-xs text-red-200" role="alert">
          <Icon name="alertTriangle" :size="15" class="mt-0.5 shrink-0" />
          <span class="min-w-0 flex-1 break-words">{{ actionError }}</span>
          <button type="button" class="shrink-0 rounded p-0.5 text-red-300 hover:bg-red-500/20 hover:text-white" aria-label="Dismiss error" @click="actionError = ''">
            <Icon name="x" :size="13" />
          </button>
        </div>

        <!-- ===================== TASK TAB ===================== -->
        <div v-if="activeTab === 'task'" class="px-6 pt-5 pb-10">
          <!-- Title -->
          <div class="group/title">
            <input
              v-if="editingTitle"
              ref="titleInput"
              v-model="titleDraft"
              type="text"
              class="w-full rounded-lg border border-brand-500/60 bg-ink-900/70 px-2 py-1 text-2xl leading-snug font-bold text-mist-100 focus:outline-none"
              maxlength="500"
              :disabled="busy"
              @keydown.enter.prevent="saveTitle"
              @keydown.esc.prevent="cancelTitle"
              @blur="saveTitle"
            />
            <button
              v-else
              type="button"
              class="block w-full rounded-lg border border-transparent px-2 py-1 -mx-2 text-left text-2xl leading-snug font-bold break-words text-mist-100 transition-colors hover:border-ink-700 hover:bg-ink-800/50"
              title="Edit title"
              @click="startTitleEdit"
            >
              {{ task.title }}
            </button>
          </div>

          <!-- Description -->
          <div class="mt-3">
            <div v-if="editingDescription" class="rounded-xl border border-brand-500/50 bg-ink-900/60 p-2">
              <textarea
                ref="descriptionInput"
                v-model="descriptionDraft"
                class="min-h-[130px] w-full resize-y border-0 bg-transparent px-1 py-1 text-[13px] leading-relaxed text-mist-100 focus:outline-none"
                rows="6"
                placeholder="Add description…"
                :disabled="busy"
                @keydown.esc.prevent="cancelDescription"
              ></textarea>
              <div class="mt-1 flex items-center justify-end gap-1.5">
                <span class="mr-auto text-[11px] text-mist-400">Markdown supported</span>
                <button type="button" class="btn btn-ghost btn-sm" :disabled="busy" @click="cancelDescription">Cancel</button>
                <button type="button" class="btn btn-primary btn-sm" :disabled="busy" @click="saveDescription">
                  <Spinner v-if="pending === 'description'" :size="12" />
                  Save
                </button>
              </div>
            </div>
            <button
              v-else
              type="button"
              class="block w-full rounded-lg border border-transparent px-2 py-2 -mx-2 text-left transition-colors hover:border-ink-700 hover:bg-ink-800/40"
              title="Edit description"
              @click="startDescriptionEdit"
            >
              <MarkdownContent v-if="descriptionText" :source="descriptionText" />
              <span v-else class="text-xs text-mist-400 italic">Add description…</span>
            </button>
          </div>

          <!-- Interactive fields -->
          <div class="mt-5 grid grid-cols-1 gap-x-10 sm:grid-cols-2">
            <!-- Status -->
            <div class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]">
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="circle" :size="14" /> Status
              </span>
              <div class="relative min-w-0 flex-1">
                <button
                  type="button"
                  class="inline-flex max-w-full items-center gap-1.5 rounded-md transition-opacity hover:opacity-85"
                  :disabled="busy"
                  aria-haspopup="menu"
                  :aria-expanded="openMenu === 'status'"
                  title="Change status"
                  @click.stop="openMenu = openMenu === 'status' ? null : 'status'"
                >
                  <StatusPill :status="task.status" size="sm" class="shrink-0" />
                  <Icon name="chevronDown" :size="13" class="text-mist-400" />
                </button>
                <div
                  v-if="openMenu === 'status'"
                  class="task-menu absolute top-full left-0 z-50 mt-1 max-h-[280px] w-[230px] overflow-y-auto rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_16px_42px_rgba(0,0,0,0.55)]"
                  role="menu"
                  @click.stop
                >
                  <button
                    v-for="opt in statusOptions"
                    :key="opt.name"
                    type="button"
                    class="flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-ink-750 disabled:cursor-not-allowed disabled:opacity-40"
                    :disabled="busy || !canReachStatus(opt.name)"
                    :title="canReachStatus(opt.name) ? `Move to ${opt.label}` : 'No allowed transition path to this status'"
                    role="menuitem"
                    @click="changeStatus(opt.name)"
                  >
                    <StatusPill :status="opt.name" size="xs" />
                    <Icon v-if="opt.name === task.status" name="check" :size="13" class="shrink-0 text-brand-400" />
                  </button>
                </div>
              </div>
            </div>

            <!-- Assignee -->
            <div class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]">
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="user" :size="14" /> Assignees
              </span>
              <div class="relative min-w-0 flex-1">
                <button
                  type="button"
                  class="inline-flex max-w-full items-center gap-1.5 rounded-md px-1 py-0.5 text-mist-200 transition-colors hover:bg-ink-800"
                  :disabled="busy"
                  aria-haspopup="menu"
                  :aria-expanded="openMenu === 'assignee'"
                  title="Change assignee"
                  @click.stop="openMenu = openMenu === 'assignee' ? null : 'assignee'"
                >
                  <template v-if="task.assignee_principal_id">
                    <Avatar :name="principalName(task.assignee_principal_id)" :seed="task.assignee_principal_id" :size="20" />
                    <span class="truncate">{{ principalName(task.assignee_principal_id) }}</span>
                  </template>
                  <span v-else class="text-mist-400">Empty</span>
                  <Icon name="chevronDown" :size="13" class="ml-1 text-mist-400" />
                </button>
                <div
                  v-if="openMenu === 'assignee'"
                  class="task-menu absolute top-full left-0 z-50 mt-1 max-h-[280px] w-[240px] overflow-y-auto rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_16px_42px_rgba(0,0,0,0.55)]"
                  role="menu"
                  @click.stop
                >
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs text-mist-300 transition-colors hover:bg-ink-750"
                    role="menuitem"
                    @click="changeAssignee('')"
                  >
                    <span class="flex h-5 w-5 items-center justify-center rounded-full border border-dashed border-ink-500 text-mist-400">
                      <Icon name="user" :size="11" />
                    </span>
                    Unassigned
                  </button>
                  <button
                    v-for="p in assigneeOptions"
                    :key="p.id"
                    type="button"
                    class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors hover:bg-ink-750"
                    :class="task.assignee_principal_id === p.id ? 'bg-brand-500/15 text-mist-100' : 'text-mist-300'"
                    role="menuitem"
                    @click="changeAssignee(p.id)"
                  >
                    <Avatar :name="p.display_name" :seed="p.id" :size="20" />
                    <span class="min-w-0 flex-1 truncate">{{ p.display_name }}{{ p.kind === 'agent' ? ' · agent' : '' }}</span>
                    <Icon v-if="task.assignee_principal_id === p.id" name="check" :size="12" class="text-brand-400" />
                  </button>
                </div>
              </div>
            </div>

            <!-- Dates -->
            <div class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]">
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="calendar" :size="14" /> Dates
              </span>
              <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                <label class="flex items-center gap-1.5 text-xs text-mist-300" title="Start date">
                  <span class="text-mist-400">Start</span>
                  <input
                    type="date"
                    class="task-date-input"
                    :value="toDateInput(task.start_date)"
                    :disabled="busy"
                    aria-label="Start date"
                    @change="onDateChange('start_date', $event)"
                  />
                  <button
                    v-if="hasStartDate"
                    type="button"
                    class="text-mist-400 hover:text-mist-100"
                    aria-label="Clear start date"
                    title="Clear start date"
                    @click="clearDate('start_date')"
                  >
                    <Icon name="x" :size="11" />
                  </button>
                </label>
                <Icon name="arrowRight" :size="12" class="shrink-0 text-mist-500" />
                <label class="flex items-center gap-1.5 text-xs text-mist-300" title="Due date">
                  <span class="text-mist-400">Due</span>
                  <input
                    type="date"
                    class="task-date-input"
                    :value="toDateInput(task.due_at)"
                    :disabled="busy"
                    aria-label="Due date"
                    @change="onDateChange('due_at', $event)"
                  />
                  <button
                    v-if="hasDueDate"
                    type="button"
                    class="text-mist-400 hover:text-mist-100"
                    aria-label="Clear due date"
                    title="Clear due date"
                    @click="clearDate('due_at')"
                  >
                    <Icon name="x" :size="11" />
                  </button>
                </label>
              </div>
            </div>

            <!-- Priority -->
            <div class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]">
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="flag" :size="14" /> Priority
              </span>
              <div class="relative min-w-0 flex-1">
                <button
                  type="button"
                  class="inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 transition-colors hover:bg-ink-800"
                  :disabled="busy"
                  aria-haspopup="menu"
                  :aria-expanded="openMenu === 'priority'"
                  title="Change priority"
                  @click.stop="openMenu = openMenu === 'priority' ? null : 'priority'"
                >
                  <PriorityBadge :value="task.priority" :size="13" />
                  <Icon name="chevronDown" :size="13" class="text-mist-400" />
                </button>
                <div
                  v-if="openMenu === 'priority'"
                  class="task-menu absolute top-full left-0 z-50 mt-1 w-[170px] rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_16px_42px_rgba(0,0,0,0.55)]"
                  role="menu"
                  @click.stop
                >
                  <button
                    v-for="opt in priorityOptions"
                    :key="opt.value"
                    type="button"
                    class="flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-ink-750"
                    :class="task.priority === opt.value ? 'bg-brand-500/15' : ''"
                    role="menuitem"
                    @click="changePriority(opt.value)"
                  >
                    <span class="inline-flex items-center gap-1.5 text-xs font-medium" :style="{ color: opt.color }">
                      <Icon name="flag" :size="13" :stroke-width="2" /> {{ opt.label }}
                    </span>
                    <Icon v-if="task.priority === opt.value" name="check" :size="12" class="text-brand-400" />
                  </button>
                </div>
              </div>
            </div>

            <!-- Time estimate -->
            <div
              v-if="!collapseEmpty || hasTimeEstimate"
              class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]"
            >
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="clock" :size="14" /> Time estimate
              </span>
              <label class="flex min-w-0 flex-1 items-center gap-1.5">
                <input
                  v-model="estimateSeconds"
                  type="number"
                  min="0"
                  step="15"
                  class="task-inline-input w-20"
                  placeholder="Empty"
                  :disabled="busy"
                  aria-label="Time estimate in minutes"
                  @change="onEstimateChange"
                />
                <span v-if="estimateSeconds !== '' && estimateSeconds !== null" class="text-[11px] text-mist-400">min</span>
                <span v-if="hasTimeEstimate" class="text-[11px] text-mist-400">({{ formatDuration(task.time_estimate_seconds) }})</span>
              </label>
            </div>

            <!-- Sprint points -->
            <div
              v-if="!collapseEmpty || hasSprintPoints"
              class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]"
            >
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="sparkles" :size="14" /> Sprint points
              </span>
              <input
                v-model="sprintPoints"
                type="number"
                min="0"
                step="1"
                class="task-inline-input w-20 flex-1"
                placeholder="Empty"
                :disabled="busy"
                aria-label="Sprint points"
                @change="onSprintPointsChange"
              />
            </div>

            <!-- Track time -->
            <div class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]">
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="timer" :size="14" /> Track time
              </span>
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <template v-if="activeTimer">
                  <span class="font-mono text-xs text-emerald-300 tabular-nums">{{ timerElapsed }}</span>
                  <button type="button" class="btn btn-danger btn-xs" :disabled="busy" @click="stopTimer">
                    <Spinner v-if="pending === 'timer-stop'" :size="11" />
                    <Icon v-else name="timer" :size="12" /> Stop
                  </button>
                </template>
                <button v-else type="button" class="btn btn-secondary btn-xs" :disabled="busy" @click="startTimer('')">
                  <Spinner v-if="pending === 'timer-start'" :size="11" />
                  <Icon v-else name="play" :size="12" /> Start
                </button>
                <span v-if="trackedSeconds > 0" class="text-[11px] text-mist-400">{{ formatDuration(trackedSeconds) }} tracked</span>
              </div>
            </div>

            <!-- Time remaining -->
            <div
              v-if="!collapseEmpty || hasTimeRemaining"
              class="flex min-h-10 items-center gap-3 border-b border-ink-700/40 py-1.5 text-[13px]"
            >
              <span class="flex w-[132px] shrink-0 items-center gap-2 text-mist-400">
                <Icon name="clock" :size="14" /> Time remaining
              </span>
              <span v-if="remainingSeconds !== null" class="text-mist-200">{{ formatDuration(remainingSeconds) }}</span>
              <span v-else class="text-mist-400">Empty</span>
            </div>

          </div>

          <button
            type="button"
            class="mt-2 inline-flex items-center gap-1.5 text-[11px] font-medium text-mist-400 transition-colors hover:text-mist-200"
            @click="collapseEmpty = !collapseEmpty"
          >
            <Icon :name="collapseEmpty ? 'chevronRight' : 'chevronDown'" :size="12" />
            {{ collapseEmpty ? 'Show empty fields' : 'Collapse empty fields' }}
          </button>

          <!-- Tags (separate management section) -->
          <section class="mt-5 rounded-xl border border-ink-700/70 bg-ink-900/30 p-3">
            <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
              <h4 class="flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
                <Icon name="hash" :size="15" class="text-brand-400" /> Tags
                <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[10px] font-medium text-mist-300 tabular-nums">{{ taskTags.length }}</span>
              </h4>
              <button type="button" class="btn btn-ghost btn-xs" @click="openTagManager">
                <Icon name="edit" :size="12" /> Manage tags
              </button>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <span
                v-for="tag in taskTags"
                :key="tag"
                class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium"
                :style="tagChipStyle(tag, projectTags)"
              >
                {{ tag }}
                <button
                  type="button"
                  class="rounded-full p-0.5 opacity-70 hover:bg-black/20 hover:opacity-100"
                  :aria-label="`Remove tag ${tag}`"
                  title="Remove tag from task"
                  @click="removeTag(tag)"
                >
                  <Icon name="x" :size="10" />
                </button>
              </span>
              <span v-if="taskTags.length === 0" class="text-xs text-mist-400 italic">No tags yet.</span>
              <div class="relative">
                <button
                  type="button"
                  class="btn btn-secondary btn-xs"
                  :disabled="busy"
                  aria-haspopup="menu"
                  :aria-expanded="tagPickerOpen"
                  title="Add a tag from the project catalog"
                  @click.stop="tagPickerOpen = !tagPickerOpen"
                >
                  <Icon name="plus" :size="12" /> Add tag
                </button>
                <div
                  v-if="tagPickerOpen"
                  class="task-menu absolute top-full left-0 z-50 mt-1 max-h-[240px] w-[230px] overflow-y-auto rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_16px_42px_rgba(0,0,0,0.55)]"
                  role="menu"
                  @click.stop
                >
                  <button
                    v-for="tag in availableTags"
                    :key="tag.id"
                    type="button"
                    class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs text-mist-300 transition-colors hover:bg-ink-750"
                    role="menuitem"
                    @click="addCatalogTag(tag.name)"
                  >
                    <span class="h-3 w-3 shrink-0 rounded-full" :style="{ backgroundColor: tag.color }"></span>
                    <span class="min-w-0 flex-1 truncate">{{ tag.name }}</span>
                  </button>
                  <p v-if="availableTags.length === 0" class="px-2 py-2 text-[11px] text-mist-400 italic">
                    All project tags are already assigned.
                  </p>
                  <div class="my-1 border-t border-ink-700"></div>
                  <button
                    type="button"
                    class="flex w-full items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-[11px] text-mist-300 transition-colors hover:bg-ink-750"
                    role="menuitem"
                    @click="openTagManager"
                  >
                    <Icon name="edit" :size="12" /> Manage tags…
                  </button>
                </div>
              </div>
            </div>
            <p class="mt-2 text-[11px] text-mist-400">
              Tags belong to this project, have a fixed color, and are picked from the catalog. Use
              <span class="text-mist-300">Manage tags</span> to add, rename, recolor or remove them.
            </p>
          </section>

          <!-- Subtasks -->
          <section class="mt-7 border-t border-ink-700 pt-4">
            <div class="mb-3 flex items-center justify-between gap-2">
              <h4 class="flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
                <Icon name="tasks" :size="15" class="text-brand-400" /> Subtasks
                <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">{{ children.length }}</span>
              </h4>
              <button type="button" class="btn btn-secondary btn-xs" :disabled="busy" @click="openSubtaskAdd">
                <Icon :name="addingSubtask ? 'x' : 'plus'" :size="12" /> {{ addingSubtask ? 'Cancel' : 'Add subtask' }}
              </button>
            </div>
            <InlineTaskComposer
              v-if="addingSubtask"
              :status="task.status"
              :pending="subtaskPending"
              :error="subtaskError"
              :indent="0"
              placeholder="Task Name"
              submit-label="Save"
              class="mb-2 rounded-lg border border-ink-700/70"
              @submit="submitDetailSubtask"
              @cancel="addingSubtask = false"
            />
            <div v-if="children.length === 0 && !addingSubtask" class="rounded-lg border border-dashed border-ink-600 px-3 py-4 text-center text-xs text-mist-400">
              No subtasks yet. Break this task down with a subtask.
            </div>
            <ul v-else-if="children.length > 0" class="space-y-1.5">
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

        <!-- ===================== TECHNICAL TAB ===================== -->
        <div v-else class="space-y-5 px-6 pt-5 pb-10">
          <section class="rounded-xl border border-ink-700 bg-ink-900/40 px-4 py-4">
            <h4 class="mb-3 text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Task metadata</h4>
            <dl class="grid grid-cols-2 gap-x-4 gap-y-3.5 text-[13px] sm:grid-cols-3">
              <div>
                <dt class="mb-1 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Workflow</dt>
                <dd class="text-mist-200">
                  <template v-if="workflow">{{ workflow.name }} · v{{ workflow.version }}</template>
                  <template v-else>v{{ task.workflow_version }}<span v-if="workflowEntry?.loading"> · loading…</span></template>
                </dd>
                <p v-if="workflowVersionNote" class="mt-1 text-[11px] leading-snug text-amber-300/90">{{ workflowVersionNote }}</p>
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
          <section class="rounded-xl border border-ink-700 bg-ink-900/40 px-4 py-4">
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

          <!-- Handoff -->
          <section class="rounded-xl border border-ink-700 bg-ink-900/40 px-4 py-4">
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

          <!-- Manual time entries -->
          <section class="rounded-xl border border-ink-700 bg-ink-900/40 px-4 py-4">
            <h4 class="mb-3 flex items-center gap-1.5 text-[13px] font-semibold text-mist-100">
              <Icon name="clock" :size="15" class="text-brand-400" /> Time entries &amp; timer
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
                <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="startTimer()">
                  <Spinner v-if="pending === 'timer-start'" :size="13" />
                  <Icon v-else name="play" :size="13" />
                  Start timer
                </button>
              </div>
              <p class="mt-2 text-[11px] text-mist-400">A running timer entry is created immediately and closed when you stop it.</p>
            </div>
          </section>
        </div>
      </div>

      <!-- ===================== RIGHT COLUMN: comments & activity ===================== -->
      <aside class="flex w-full shrink-0 flex-col border-t border-ink-700 bg-ink-900/20 md:sticky md:top-0 md:max-h-[calc(100vh-61px)] md:w-[330px] md:border-t-0 md:border-l xl:w-[370px]">
        <div class="flex shrink-0 items-center justify-between gap-2 border-b border-ink-700 px-4 py-3">
          <h4 class="text-[13px] font-semibold text-mist-100">Comments &amp; activity</h4>
          <span class="flex items-center gap-1.5 text-[11px] text-mist-400">
            <Spinner v-if="feedLoading" :size="11" />
            <Icon v-else name="clock" :size="13" />
            {{ activity.length + comments.length }}
          </span>
        </div>

        <div class="min-h-0 flex-1 overflow-y-auto px-4 py-3">
          <p v-if="feedError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-[11px] text-red-200">{{ feedError }}</p>
          <p v-else-if="!feedLoading && feedItems.length === 0" class="py-6 text-center text-xs text-mist-400">
            No comments or activity yet.
          </p>
          <div v-for="section in feedSections" :key="section.label" class="mb-4 last:mb-0">
            <div class="mb-2 flex items-center gap-2">
              <span class="min-w-0 flex-1 border-t border-ink-700/70"></span>
              <span class="shrink-0 text-[10px] font-medium text-mist-400">{{ section.label }}</span>
              <span class="min-w-0 flex-1 border-t border-ink-700/70"></span>
            </div>
            <ul class="space-y-3">
              <li v-for="item in section.items" :key="item.id">
                <div v-if="item.kind === 'activity'" class="flex items-start gap-2 text-[11px] text-mist-400">
                  <span class="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-ink-700/70 text-mist-300">
                    <Icon :name="item.icon ?? 'edit'" :size="11" />
                  </span>
                  <div class="min-w-0 flex-1">
                    <p class="leading-snug text-mist-300">
                      <span class="font-medium text-mist-200">{{ principalName(item.authorId) }}</span>
                      {{ item.text }}
                    </p>
                    <p class="mt-0.5 text-[10px] text-mist-400/80">{{ formatDateTime(item.createdAt) }}</p>
                  </div>
                </div>
                <div v-else class="rounded-lg border border-ink-700 bg-ink-800/70 px-3 py-2">
                  <div class="mb-1 flex items-center gap-2">
                    <Avatar :name="principalName(item.authorId)" :seed="item.authorId" :size="20" />
                    <span class="min-w-0 flex-1 truncate text-xs font-medium text-mist-200">{{ principalName(item.authorId) }}</span>
                    <span class="shrink-0 text-[10px] text-mist-400">{{ formatDateTime(item.createdAt) }}</span>
                  </div>
                  <MarkdownContent :source="item.body" class="text-[12px]" />
                </div>
              </li>
            </ul>
          </div>
        </div>

        <form class="shrink-0 border-t border-ink-700 p-3" @submit.prevent="submitComment">
          <label for="task-comment-input" class="sr-only">Write a comment</label>
          <textarea
            id="task-comment-input"
            v-model="newComment"
            class="input min-h-[68px] resize-y text-[12px]"
            rows="3"
            placeholder="Write a comment…"
            :disabled="commentPending"
            @keydown.ctrl.enter.prevent="submitComment"
            @keydown.meta.enter.prevent="submitComment"
          ></textarea>
          <div class="mt-2 flex items-center justify-between gap-2">
            <span class="text-[10px] text-mist-400">Markdown supported · Ctrl/⌘ + Enter to post</span>
            <button type="submit" class="btn btn-primary btn-sm" :disabled="commentPending || !newComment.trim()">
              <Spinner v-if="commentPending" :size="12" />
              <Icon v-else name="send" :size="12" />
              Comment
            </button>
          </div>
        </form>
      </aside>
    </div>
  </SideDrawer>
  <TagManagerModal :open="tagManagerOpen" :project-id="pid" @close="tagManagerOpen = false" />
</template>
