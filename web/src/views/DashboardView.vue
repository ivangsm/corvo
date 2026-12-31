<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Avatar from '../components/Avatar.vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import PriorityBadge from '../components/PriorityBadge.vue'
import MarkdownContent from '../components/MarkdownContent.vue'
import ProjectSelect from '../components/ProjectSelect.vue'
import Spinner from '../components/Spinner.vue'
import StatusPill from '../components/StatusPill.vue'
import { apiGet, errorDetail, errorText } from '../lib/api'
import {
  avatarColor,
  formatDate,
  formatDateTime,
  formatDuration,
  orderedStatuses,
  parseDate,
  PRIORITY_FILTER_OPTIONS,
  priorityInfo,
  projectColor,
  relativeTime,
  statusProgress,
  statusStyle,
  tagChipStyle,
} from '../lib/format'
import { navigate } from '../lib/router'
import {
  activeProject,
  activeProjectId,
  activeWorkspaceId,
  activeWorkspaceName,
  activeWorkflowEntry,
  activeWorkflow,
  createDefaultWorkflow,
  ensureProjectTags,
  ensureStats,
  ensureTasks,
  ensureWorkflow,
  me,
  principalName,
  principals,
  projects,
  projectsError,
  refreshDirectory,
  statsCache,
  tagsCache,
  tasksCache,
  workspaces,
  workspaceProjects,
} from '../lib/store'
import { clearTaskFilters, taskViewState } from '../lib/taskViewState'
import { openProjectModal, openWorkspaceModal } from '../lib/ui'
import { goTo } from '../lib/nav'
import { toastError, toastSuccess } from '../lib/toast'
import type { Task, TaskActivity, TaskComment } from '../lib/types'

const refreshing = ref(false)
const creatingWorkflow = ref(false)

const project = computed(() => activeProject.value)
const projectId = computed(() => activeProjectId.value)
const statsEntry = computed(() => (projectId.value ? statsCache[projectId.value] : undefined))
const stats = computed(() => statsEntry.value?.stats ?? null)
const statsLoading = computed(() => {
  if (stats.value) return false
  const entry = statsEntry.value
  return !entry || entry.status === 'idle' || entry.loading
})
const statsError = computed(() =>
  !stats.value && statsEntry.value?.status === 'error' ? statsEntry.value.error || 'Failed to load project stats' : '',
)
const workflowEntry = computed(() => (projectId.value ? activeWorkflowEntry.value : undefined))

const canCreateProject = computed(() => workspaces.value.length > 0 || !!activeWorkspaceId.value)

const statusRows = computed(() => {
  const s = stats.value
  if (!s) return []
  const byStatus = s.tasks_by_status ?? {}
  const defs = orderedStatuses(activeWorkflow.value, tasksCache[projectId.value]?.tasks ?? [])
  const seen = new Set<string>()
  const rows: Array<{ name: string; label: string; count: number; wipLimit: number | null }> = []
  for (const d of defs) {
    seen.add(d.name)
    rows.push({ name: d.name, label: statusStyle(d.name).label, count: byStatus[d.name] ?? 0, wipLimit: d.wip_limit ?? null })
  }
  for (const [name, count] of Object.entries(byStatus)) {
    if (seen.has(name)) continue
    rows.push({ name, label: statusStyle(name).label, count, wipLimit: null })
  }
  return rows
})

const statusMax = computed(() => Math.max(1, ...statusRows.value.map((r) => r.count)))
const statusWorkloadSegments = computed(() => {
  const total = stats.value?.tasks_total ?? 0
  if (total <= 0) return []
  return statusRows.value
    .filter((row) => row.count > 0)
    .map((row) => ({ ...row, widthPct: Math.max(1.5, (row.count / total) * 100) }))
})

const priorityRows = computed(() => {
  const s = stats.value
  const byPriority = s?.tasks_by_priority ?? {}
  return PRIORITY_FILTER_OPTIONS.map((value) => ({
    value,
    label: priorityInfo(value).label,
    color: priorityInfo(value).color,
    count: Number(byPriority[String(value)] ?? 0),
  }))
})
const priorityMax = computed(() => Math.max(1, ...priorityRows.value.map((r) => r.count)))

const activeTasks = computed<Task[]>(() => (projectId.value ? (tasksCache[projectId.value]?.tasks ?? []) : []))
const projectTagCatalog = computed(() => (projectId.value ? (tagsCache[projectId.value]?.tags ?? []) : []))

function statusKind(status: string): ReturnType<typeof statusProgress>['kind'] {
  return statusProgress(status).kind
}
function isCompletedTask(task: Task): boolean {
  return statusKind(task.status) === 'check'
}
function isCancelledTask(task: Task): boolean {
  return statusKind(task.status) === 'cancelled'
}
function isOpenTask(task: Task): boolean {
  return !isCompletedTask(task) && !isCancelledTask(task)
}
function isInProgressTask(task: Task): boolean {
  return isOpenTask(task) && statusKind(task.status) === 'pie'
}
function startOfTodayMs(): number {
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  return d.getTime()
}
function endOfCurrentWeekMs(): number {
  const d = new Date()
  d.setHours(23, 59, 59, 999)
  const day = d.getDay()
  const daysUntilSunday = day === 0 ? 0 : 7 - day
  d.setDate(d.getDate() + daysUntilSunday)
  return d.getTime()
}
function startOfCurrentWeekMs(): number {
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  const sinceMonday = (d.getDay() + 6) % 7
  d.setDate(d.getDate() - sinceMonday)
  return d.getTime()
}

const unassignedOpenCount = computed(
  () => activeTasks.value.filter((t) => isOpenTask(t) && !t.assignee_principal_id).length,
)
const inProgressCount = computed(() => activeTasks.value.filter((t) => isInProgressTask(t)).length)
const openTasksCount = computed(() => activeTasks.value.filter((t) => isOpenTask(t)).length)
const completedCount = computed(() => activeTasks.value.filter((t) => isCompletedTask(t)).length)
const overdueTasks = computed(() => {
  const today = startOfTodayMs()
  return activeTasks.value
    .filter((t) => isOpenTask(t) && t.due_at && new Date(t.due_at).getTime() < today)
    .slice()
    .sort((a, b) => new Date(a.due_at ?? 0).getTime() - new Date(b.due_at ?? 0).getTime())
})
const overdueCount = computed(() => overdueTasks.value.length)

interface AssigneeSummary {
  key: string
  principalId: string | null
  label: string
  color: string
  count: number
  percent: number
}

function summarizeByAssignee(tasks: Task[]): AssigneeSummary[] {
  const map = new Map<string, { id: string | null; count: number }>()
  for (const task of tasks) {
    const id = task.assignee_principal_id ?? null
    const key = id ?? '__unassigned__'
    const cur = map.get(key) ?? { id, count: 0 }
    cur.count++
    map.set(key, cur)
  }
  const total = tasks.length || 1
  return Array.from(map.entries())
    .map(([key, value]) => ({
      key,
      principalId: value.id,
      label: value.id ? principalName(value.id) : 'Unassigned',
      color: value.id ? avatarColor(value.id) : '#64748b',
      count: value.count,
      percent: (value.count / total) * 100,
    }))
    .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label))
}

const totalByAssignee = computed(() => summarizeByAssignee(activeTasks.value))
const openByAssignee = computed(() => summarizeByAssignee(activeTasks.value.filter((t) => isOpenTask(t))))
const openByAssigneeMax = computed(() => Math.max(1, ...openByAssignee.value.map((r) => r.count)))

const assigneeDonutStyle = computed<Record<string, string>>(() => {
  const rows = totalByAssignee.value
  if (rows.length === 0) return { background: '#222732' }
  let acc = 0
  const stops: string[] = []
  for (const row of rows) {
    const start = acc
    acc += row.percent
    stops.push(`${row.color} ${start.toFixed(2)}% ${Math.min(100, acc).toFixed(2)}%`)
  }
  return { background: `conic-gradient(${stops.join(', ')})` }
})

const completedThisWeek = computed(() => {
  const from = startOfCurrentWeekMs()
  return activeTasks.value
    .filter((t) => isCompletedTask(t))
    .filter((t) => {
      const updated = parseDate(t.updated_at)
      return !!updated && updated.getTime() >= from
    })
    .slice()
    .sort((a, b) => (b.updated_at ?? '').localeCompare(a.updated_at ?? ''))
    .slice(0, 8)
})

const dueFilter = ref<'all' | 'overdue' | 'week'>('all')
const dueTasks = computed(() => {
  const today = startOfTodayMs()
  const endOfWeek = endOfCurrentWeekMs()
  return activeTasks.value
    .filter((t) => isOpenTask(t) && !!t.due_at)
    .filter((t) => {
      const due = parseDate(t.due_at)
      if (!due) return false
      const ms = due.getTime()
      if (dueFilter.value === 'overdue') return ms < today
      if (dueFilter.value === 'week') return ms >= today && ms <= endOfWeek
      return ms <= endOfWeek
    })
    .slice()
    .sort((a, b) => new Date(a.due_at ?? 0).getTime() - new Date(b.due_at ?? 0).getTime())
})

function isOverdueTask(task: Task): boolean {
  const due = parseDate(task.due_at)
  return !!due && due.getTime() < startOfTodayMs()
}

const recentActivity = ref<TaskActivity[]>([])
const recentComments = ref<TaskComment[]>([])
const activityLoading = ref(false)
const activityError = ref('')

async function loadActivity() {
  const pid = projectId.value
  if (!pid) return
  activityLoading.value = true
  activityError.value = ''
  try {
    const res = await apiGet<{ activity?: TaskActivity[]; comments?: TaskComment[] }>(
      `/v1/projects/${encodeURIComponent(pid)}/activity`,
      { limit: 25 },
    )
    recentActivity.value = Array.isArray(res?.activity) ? res.activity : []
    recentComments.value = Array.isArray(res?.comments) ? res.comments : []
  } catch (err) {
    activityError.value = errorText(err, 'Could not load recent activity')
  } finally {
    activityLoading.value = false
  }
}

const ACTIVITY_FIELD_LABELS: Record<string, string> = {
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

function describeDashboardActivity(event: TaskActivity): string {
  let meta: Record<string, unknown> = {}
  try {
    const parsed = JSON.parse(event.metadata_json || '{}') as unknown
    if (parsed && typeof parsed === 'object') meta = parsed as Record<string, unknown>
  } catch {
    meta = {}
  }
  switch (event.action) {
    case 'task.create':
      return 'created a task'
    case 'task.update': {
      const fields = Array.isArray(meta['changed_fields'])
        ? (meta['changed_fields'] as unknown[]).filter((x): x is string => typeof x === 'string')
        : []
      const labels = fields.map((f) => ACTIVITY_FIELD_LABELS[f] ?? f.replace(/_/g, ' '))
      return labels.length ? `updated ${labels.join(', ')}` : 'updated a task'
    }
    case 'task.transition': {
      const from = typeof meta['from_status'] === 'string' ? meta['from_status'] : ''
      const to = typeof meta['to_status'] === 'string' ? meta['to_status'] : ''
      if (from && to) return `changed status from ${statusStyle(from).label} to ${statusStyle(to).label}`
      return 'changed a task status'
    }
    case 'task.claim':
      return 'claimed a task'
    case 'task.lease.renew':
      return 'renewed a task lease'
    default:
      return event.action.replace(/[._]/g, ' ')
  }
}

interface DashboardFeedItem {
  id: string
  kind: 'activity' | 'comment'
  authorId: string
  taskId: string
  createdAt: string
  text: string
  body?: string
}

const dashboardFeed = computed<DashboardFeedItem[]>(() => {
  const items: DashboardFeedItem[] = []
  for (const event of recentActivity.value) {
    items.push({
      id: 'activity:' + event.id,
      kind: 'activity',
      authorId: event.actor_principal_id,
      taskId: event.task_id ?? '',
      createdAt: event.created_at,
      text: describeDashboardActivity(event),
    })
  }
  for (const comment of recentComments.value) {
    items.push({
      id: 'comment:' + comment.id,
      kind: 'comment',
      authorId: comment.author_principal_id,
      taskId: comment.task_id,
      createdAt: comment.created_at,
      text: 'commented on a task',
      body: comment.body,
    })
  }
  return items.sort((a, b) => (b.createdAt ?? '').localeCompare(a.createdAt ?? '')).slice(0, 12)
})

const taskTitleById = computed<Map<string, string>>(() => {
  const map = new Map<string, string>()
  for (const task of activeTasks.value) map.set(task.id, task.title)
  return map
})

function taskTitle(taskId: string): string {
  return taskTitleById.value.get(taskId) ?? taskId
}

function openDashboardTask(taskId: string) {
  const pid = projectId.value
  if (!pid) return
  navigate('/tasks', { project: pid, task: taskId, view: 'list' })
}

function openAssigneeTasks(principalId: string | null) {
  const pid = projectId.value
  if (!pid) return
  clearTaskFilters()
  taskViewState.assignee = principalId ?? '__unassigned__'
  navigate('/tasks', { project: pid, view: 'list' })
}


function loadForProject(pid: string) {
  if (!pid) return
  void ensureStats(pid).catch(() => undefined)
  void ensureWorkflow(pid).catch(() => undefined)
  void ensureTasks(pid).catch(() => undefined)
  void ensureProjectTags(pid).catch(() => undefined)
  void loadActivity()
}

watch(
  projectId,
  (pid) => loadForProject(pid),
  { immediate: true },
)

watch(
  () => projects.value.length,
  () => {
    if (activeWorkspaceId.value) void ensureTasksForWorkspace()
  },
)

function ensureTasksForWorkspace() {
  const list = workspaceProjects.value
  return Promise.allSettled(list.map((p) => ensureTasks(p.id))).then(() => undefined)
}

async function refresh() {
  if (refreshing.value) return
  const pid = projectId.value
  refreshing.value = true
  try {
    if (pid) {
      const results = await Promise.allSettled([
        ensureStats(pid, true),
        ensureWorkflow(pid, true),
        ensureTasks(pid, true),
        ensureProjectTags(pid, true),
        loadActivity(),
      ])
      const failed = results.find((r): r is PromiseRejectedResult => r.status === 'rejected')
      if (failed) toastError(errorText(failed.reason, 'Could not refresh dashboard'), errorDetail(failed.reason))
    } else {
      await refreshDirectory()
    }
  } finally {
    refreshing.value = false
  }
}

async function setupWorkflow() {
  const pid = projectId.value
  if (!pid || creatingWorkflow.value) return
  creatingWorkflow.value = true
  try {
    const wf = await createDefaultWorkflow(pid)
    toastSuccess('Default workflow created', `${wf.name} · v${wf.version}`)
    await ensureTasks(pid, true).catch(() => undefined)
    await ensureStats(pid, true).catch(() => undefined)
  } catch (err) {
    toastError(errorText(err, 'Could not create default workflow'), errorDetail(err))
  } finally {
    creatingWorkflow.value = false
  }
}

function openStatus(statusName: string) {
  const pid = projectId.value
  if (!pid) return
  clearTaskFilters()
  taskViewState.status = statusName
  navigate('/tasks', { project: pid, view: 'list' })
}

function openList() {
  if (projectId.value) navigate('/tasks', { project: projectId.value, view: 'list' })
}
function openBoard() {
  if (projectId.value) navigate('/tasks', { project: projectId.value, view: 'board' })
}

function newProject() {
  if (canCreateProject.value) openProjectModal()
  else openWorkspaceModal()
}

function onSelectProjectFromCard(id: string) {
  navigate('/tasks', { project: id })
}
</script>

<template>
  <div class="h-full overflow-y-auto">
    <div class="mx-auto max-w-7xl px-5 py-5">
      <!-- Header -->
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-xs text-mist-400">{{ activeWorkspaceName }}</p>
          <h1 class="mt-0.5 text-xl font-bold tracking-tight text-mist-100">Home</h1>
          <p class="mt-1 text-[13px] text-mist-400">Project health, workload and quick links.</p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <ProjectSelect aria-label="Select project for dashboard" placeholder="Select a project…" />
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="refreshing"
            title="Refresh dashboard"
            aria-label="Refresh dashboard"
            @click="refresh"
          >
            <Spinner v-if="refreshing" :size="13" />
            <Icon v-else name="refresh" :size="14" />
            Refresh
          </button>
        </div>
      </div>

      <!-- No projects in workspace -->
      <div v-if="projects.length === 0" class="mt-6 space-y-4">
        <ErrorBanner v-if="projectsError" :message="projectsError" show-retry @retry="refresh" />
        <EmptyState
          icon="home"
          title="Welcome to Corvo"
          description="Create a workspace and your first project to start tracking tasks, handoffs and time. The dashboard will show live stats for the selected project."
        >
          <button type="button" class="btn btn-primary btn-sm" @click="openWorkspaceModal">
            <Icon name="building" :size="14" /> New Workspace
          </button>
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="!canCreateProject"
            :title="canCreateProject ? 'Create a project' : 'Create a workspace first'"
            @click="newProject"
          >
            <Icon name="plus" :size="14" /> New Project
          </button>
        </EmptyState>
      </div>

      <!-- No project selected: quick picker -->
      <div v-else-if="!project" class="mt-6">
        <div class="rounded-xl border border-ink-700 bg-ink-850/70 p-5">
          <h2 class="text-sm font-semibold text-mist-100">Choose a project</h2>
          <p class="mt-1 text-xs text-mist-400">
            Select a project above or pick one from {{ activeWorkspaceName }} to view its dashboard.
          </p>
          <div class="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <button
              v-for="p in workspaceProjects"
              :key="p.id"
              type="button"
              class="flex items-center gap-3 rounded-xl border border-ink-700 bg-ink-800/70 p-3 text-left transition-colors hover:border-brand-500/50 hover:bg-ink-750"
              @click="onSelectProjectFromCard(p.id)"
            >
              <span
                class="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg text-xs font-bold text-white"
                :style="{ backgroundColor: projectColor(p.id) }"
              >
                {{ (p.name || 'P').slice(0, 1).toUpperCase() }}
              </span>
              <span class="min-w-0 flex-1">
                <span class="block truncate text-[13px] font-medium text-mist-100">{{ p.name }}</span>
                <span class="block truncate text-[11px] text-mist-400">{{ p.description?.trim() || 'Open project' }}</span>
              </span>
              <Icon name="chevronRight" :size="15" class="text-mist-400" />
            </button>
          </div>
          <p v-if="workspaceProjects.length === 0" class="mt-3 text-xs text-mist-400">
            This workspace has no projects yet.
            <button type="button" class="link" @click="newProject">Create a project</button>
          </p>
        </div>
      </div>

      <!-- Active project dashboard -->
      <template v-else>
        <!-- Loading skeleton -->
        <div v-if="statsLoading" class="mt-5 space-y-4" aria-busy="true">
          <div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <div v-for="n in 8" :key="n" class="skeleton h-[104px] rounded-xl"></div>
          </div>
          <div class="grid grid-cols-1 gap-4 xl:grid-cols-3">
            <div class="skeleton h-64 rounded-xl xl:col-span-2"></div>
            <div class="skeleton h-64 rounded-xl"></div>
          </div>
        </div>

        <!-- Error -->
        <div v-else-if="statsError" class="mt-5">
          <ErrorBanner :message="`Could not load project stats: ${statsError}`" show-retry @retry="refresh" />
        </div>

        <!-- Stats -->
        <div v-else-if="stats" class="mt-5 space-y-4">
          <!-- Stat cards -->
          <div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <!-- Tasks total -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Tasks total</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-brand-500/15 text-brand-400">
                  <Icon name="tasks" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ stats.tasks_total }}</p>
              <p class="mt-1 text-[11px] text-mist-400">
                {{ statusRows.length }} status{{ statusRows.length === 1 ? '' : 'es' }} in workflow
              </p>
            </div>

            <!-- Claimed -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Claimed tasks</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-emerald-500/15 text-emerald-400">
                  <Icon name="key" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ stats.claimed_tasks }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Tasks with an active lease</p>
            </div>

            <!-- Stuck leases -->
            <div class="card p-4" :class="stats.stuck_lease_tasks > 0 ? 'border-amber-500/40' : ''">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Stuck leases</span>
                <span
                  class="flex h-7 w-7 items-center justify-center rounded-lg"
                  :class="stats.stuck_lease_tasks > 0 ? 'bg-amber-500/15 text-amber-400' : 'bg-ink-700/70 text-mist-400'"
                >
                  <Icon name="alertTriangle" :size="15" />
                </span>
              </div>
              <p
                class="mt-2 text-2xl font-bold tabular-nums"
                :class="stats.stuck_lease_tasks > 0 ? 'text-amber-300' : 'text-mist-100'"
              >
                {{ stats.stuck_lease_tasks }}
              </p>
              <p class="mt-1 text-[11px] text-mist-400">Leases expired or missing expiry</p>
            </div>

            <!-- Handoffs -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Handoffs</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-sky-500/15 text-sky-400">
                  <Icon name="send" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ stats.handoffs_total }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Recorded handoff summaries</p>
            </div>

            <!-- Transitions -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Transitions</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-violet-500/15 text-violet-300">
                  <Icon name="arrowRight" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ stats.transitions_total }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Status changes across all tasks</p>
            </div>

            <!-- Avg cycle -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Avg cycle time</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-amber-500/15 text-amber-400">
                  <Icon name="clock" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">
                {{ stats.avg_cycle_seconds > 0 ? formatDuration(stats.avg_cycle_seconds) : '—' }}
              </p>
              <p class="mt-1 text-[11px] text-mist-400">
                {{ stats.avg_cycle_seconds > 0 ? 'Creation to first terminal state' : 'No completed tasks yet' }}
              </p>
            </div>

            <!-- Tracked human -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Tracked · Human</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-teal-500/15 text-teal-300">
                  <Icon name="user" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ formatDuration(stats.tracked_seconds_human) }}</p>
              <p class="mt-1 text-[11px] text-mist-400">{{ stats.tracked_seconds_human.toLocaleString() }} seconds by humans</p>
            </div>

            <!-- Tracked agent -->
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Tracked · Agent</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-fuchsia-500/15 text-fuchsia-300">
                  <Icon name="agent" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ formatDuration(stats.tracked_seconds_agent) }}</p>
              <p class="mt-1 text-[11px] text-mist-400">{{ stats.tracked_seconds_agent.toLocaleString() }} seconds by agents</p>
            </div>
          </div>

          <!-- Actionable KPI cards -->
          <div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <button
              type="button"
              class="card flex flex-col p-4 text-left transition-colors hover:border-ink-600"
              title="View unassigned open tasks"
              @click="openAssigneeTasks(null)"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Unassigned</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-sky-500/15 text-sky-300">
                  <Icon name="user" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ unassignedOpenCount }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Open tasks without an assignee</p>
            </button>
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">In progress</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-amber-500/15 text-amber-300">
                  <Icon name="clock" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ inProgressCount }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Scoping, design, development, review or testing</p>
            </div>
            <div class="card p-4">
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Completed</span>
                <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-emerald-500/15 text-emerald-300">
                  <Icon name="check" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold text-mist-100 tabular-nums">{{ completedCount }}</p>
              <p class="mt-1 text-[11px] text-mist-400">Done, shipped or closed tasks</p>
            </div>
            <button
              type="button"
              class="card flex flex-col p-4 text-left transition-colors hover:border-ink-600"
              :class="overdueCount > 0 ? 'border-red-500/35' : ''"
              title="View due tasks"
              @click="dueFilter = 'overdue'"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Overdue</span>
                <span
                  class="flex h-7 w-7 items-center justify-center rounded-lg"
                  :class="overdueCount > 0 ? 'bg-red-500/15 text-red-300' : 'bg-ink-700/70 text-mist-400'"
                >
                  <Icon name="alertTriangle" :size="15" />
                </span>
              </div>
              <p class="mt-2 text-2xl font-bold tabular-nums" :class="overdueCount > 0 ? 'text-red-300' : 'text-mist-100'">
                {{ overdueCount }}
              </p>
              <p class="mt-1 text-[11px] text-mist-400">Open tasks past their due date</p>
            </button>
          </div>

          <!-- Assignee charts -->
          <div class="grid grid-cols-1 gap-4 xl:grid-cols-3">
            <!-- Total tasks by assignee -->
            <section class="card p-4">
              <div class="mb-3 flex items-center justify-between gap-2">
                <h2 class="text-sm font-semibold text-mist-100">Total tasks by assignee</h2>
                <span class="text-[11px] text-mist-400">{{ activeTasks.length }} tasks</span>
              </div>
              <div v-if="totalByAssignee.length" class="flex flex-wrap items-center gap-5">
                <div
                  class="relative h-40 w-40 shrink-0 rounded-full"
                  :style="assigneeDonutStyle"
                  role="img"
                  aria-label="Task distribution by assignee"
                >
                  <div class="absolute inset-[24%] flex flex-col items-center justify-center rounded-full bg-ink-850">
                    <span class="text-xl font-bold text-mist-100 tabular-nums">{{ activeTasks.length }}</span>
                    <span class="text-[10px] text-mist-400">tasks</span>
                  </div>
                </div>
                <ul class="min-w-0 flex-1 space-y-1">
                  <li v-for="row in totalByAssignee" :key="row.key">
                    <button
                      type="button"
                      class="flex w-full items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs transition-colors hover:bg-ink-750"
                      :title="`Filter tasks assigned to ${row.label}`"
                      @click="openAssigneeTasks(row.principalId)"
                    >
                      <span class="h-2.5 w-2.5 shrink-0 rounded-full" :style="{ backgroundColor: row.color }"></span>
                      <span class="min-w-0 flex-1 truncate text-mist-200">{{ row.label }}</span>
                      <span class="shrink-0 font-semibold text-mist-100 tabular-nums">{{ row.count }}</span>
                      <span class="w-10 shrink-0 text-right text-[11px] text-mist-400 tabular-nums">{{ row.percent.toFixed(1) }}%</span>
                    </button>
                  </li>
                </ul>
              </div>
              <p v-else class="py-6 text-center text-xs text-mist-400">No tasks yet.</p>
            </section>

            <!-- Open tasks by assignee -->
            <section class="card p-4">
              <div class="mb-3 flex items-center justify-between gap-2">
                <h2 class="text-sm font-semibold text-mist-100">Open tasks by assignee</h2>
                <span class="text-[11px] text-mist-400">{{ openTasksCount }} open</span>
              </div>
              <div v-if="openByAssignee.length" class="space-y-2.5">
                <button
                  v-for="row in openByAssignee"
                  :key="row.key"
                  type="button"
                  class="block w-full rounded-md px-1 py-0.5 text-left transition-colors hover:bg-ink-750/60"
                  :title="`Filter open tasks assigned to ${row.label}`"
                  @click="openAssigneeTasks(row.principalId)"
                >
                  <div class="mb-1 flex items-center justify-between gap-2 text-xs">
                    <span class="min-w-0 truncate text-mist-200">{{ row.label }}</span>
                    <span class="shrink-0 font-semibold text-mist-300 tabular-nums">{{ row.count }}</span>
                  </div>
                  <div class="h-2 overflow-hidden rounded-full bg-ink-700/70">
                    <span
                      class="block h-full rounded-full"
                      :style="{ width: Math.max(3, Math.round((row.count / openByAssigneeMax) * 100)) + '%', backgroundColor: row.color }"
                    ></span>
                  </div>
                </button>
              </div>
              <p v-else class="py-6 text-center text-xs text-mist-400">No open tasks.</p>
            </section>

            <!-- Completed this week -->
            <section class="card p-4">
              <div class="mb-3 flex items-center justify-between gap-2">
                <h2 class="text-sm font-semibold text-mist-100">Tasks completed this week</h2>
                <span class="text-[11px] text-mist-400">{{ completedThisWeek.length }}</span>
              </div>
              <ul v-if="completedThisWeek.length" class="max-h-[230px] space-y-1.5 overflow-y-auto pr-1">
                <li v-for="task in completedThisWeek" :key="task.id">
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 rounded-lg px-1.5 py-1.5 text-left transition-colors hover:bg-ink-750"
                    :title="`Open ${task.title}`"
                    @click="openDashboardTask(task.id)"
                  >
                    <Avatar
                      v-if="task.assignee_principal_id"
                      :name="principalName(task.assignee_principal_id)"
                      :seed="task.assignee_principal_id"
                      :size="22"
                    />
                    <span
                      v-else
                      class="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-300"
                    >
                      <Icon name="check" :size="12" />
                    </span>
                    <span class="min-w-0 flex-1">
                      <span class="block truncate text-xs font-medium text-mist-100">{{ task.title }}</span>
                      <span class="block truncate text-[10px] text-mist-400">
                        {{ statusStyle(task.status).label }} · {{ formatDate(task.updated_at) }}
                      </span>
                    </span>
                  </button>
                </li>
              </ul>
              <p v-else class="py-6 text-center text-xs text-mist-400">No tasks completed this week.</p>
            </section>
          </div>

          <!-- Due tasks + latest activity -->
          <div class="grid grid-cols-1 gap-4 xl:grid-cols-3">
            <!-- Due this week or overdue -->
            <section class="card min-w-0 p-4 xl:col-span-2">
              <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
                <h2 class="flex items-center gap-2 text-sm font-semibold text-mist-100">
                  Tasks due this week or overdue
                  <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">{{ dueTasks.length }}</span>
                </h2>
                <div class="flex items-center rounded-lg border border-ink-700 bg-ink-850 p-0.5" role="group" aria-label="Due date filter">
                  <button
                    type="button"
                    class="rounded-md px-2 py-1 text-[11px] font-medium transition-colors"
                    :class="dueFilter === 'all' ? 'bg-brand-500/20 text-mist-100 ring-1 ring-brand-500/40' : 'text-mist-400 hover:text-mist-200'"
                    @click="dueFilter = 'all'"
                  >
                    All
                  </button>
                  <button
                    type="button"
                    class="rounded-md px-2 py-1 text-[11px] font-medium transition-colors"
                    :class="dueFilter === 'overdue' ? 'bg-red-500/20 text-red-200 ring-1 ring-red-500/40' : 'text-mist-400 hover:text-mist-200'"
                    @click="dueFilter = 'overdue'"
                  >
                    Overdue ({{ overdueCount }})
                  </button>
                  <button
                    type="button"
                    class="rounded-md px-2 py-1 text-[11px] font-medium transition-colors"
                    :class="dueFilter === 'week' ? 'bg-brand-500/20 text-mist-100 ring-1 ring-brand-500/40' : 'text-mist-400 hover:text-mist-200'"
                    @click="dueFilter = 'week'"
                  >
                    This week
                  </button>
                </div>
              </div>
              <div v-if="dueTasks.length" class="max-h-[360px] overflow-auto rounded-lg border border-ink-700/70">
                <table class="w-full min-w-[620px] border-collapse text-left text-xs">
                  <thead class="sticky top-0 z-10 bg-ink-800/95 text-[10px] tracking-wider text-mist-400 uppercase">
                    <tr>
                      <th class="px-3 py-2 font-semibold">Name</th>
                      <th class="px-3 py-2 font-semibold">Assignee</th>
                      <th class="px-3 py-2 font-semibold">Due date</th>
                      <th class="px-3 py-2 font-semibold">Priority</th>
                      <th class="px-3 py-2 font-semibold">Tags</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr
                      v-for="task in dueTasks"
                      :key="task.id"
                      class="cursor-pointer border-t border-ink-700/50 transition-colors hover:bg-ink-750/50"
                      tabindex="0"
                      :title="`Open ${task.title}`"
                      @click="openDashboardTask(task.id)"
                      @keydown.enter.prevent="openDashboardTask(task.id)"
                    >
                      <td class="max-w-[340px] px-3 py-2">
                        <div class="truncate font-medium text-mist-100">{{ task.title }}</div>
                      </td>
                      <td class="px-3 py-2">
                        <div v-if="task.assignee_principal_id" class="flex items-center gap-1.5">
                          <Avatar :name="principalName(task.assignee_principal_id)" :seed="task.assignee_principal_id" :size="20" />
                          <span class="truncate text-mist-300">{{ principalName(task.assignee_principal_id) }}</span>
                        </div>
                        <span v-else class="text-mist-400">Unassigned</span>
                      </td>
                      <td class="px-3 py-2" :class="isOverdueTask(task) ? 'text-red-300' : 'text-mist-300'">
                        {{ formatDate(task.due_at, { withYear: true }) }}
                      </td>
                      <td class="px-3 py-2">
                        <PriorityBadge :value="task.priority" :size="12" />
                      </td>
                      <td class="px-3 py-2">
                        <div class="flex flex-wrap gap-1">
                          <span
                            v-for="tag in (task.tags ?? []).slice(0, 2)"
                            :key="tag"
                            class="rounded-full px-1.5 py-[1px] text-[10px] font-medium"
                            :style="tagChipStyle(tag, projectTagCatalog)"
                          >
                            {{ tag }}
                          </span>
                          <span v-if="(task.tags ?? []).length > 2" class="text-[10px] text-mist-400">+{{ (task.tags ?? []).length - 2 }}</span>
                          <span v-if="!(task.tags ?? []).length" class="text-mist-400">—</span>
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-else class="py-8 text-center text-xs text-mist-400">No tasks due this week or overdue.</p>
            </section>

            <!-- Latest activity -->
            <section class="card min-w-0 p-4">
              <div class="mb-3 flex items-center justify-between gap-2">
                <h2 class="text-sm font-semibold text-mist-100">Latest activity</h2>
                <Spinner v-if="activityLoading" :size="13" class="text-mist-400" />
              </div>
              <p v-if="activityError" class="text-xs text-red-300">{{ activityError }}</p>
              <ul v-else-if="dashboardFeed.length" class="max-h-[360px] space-y-3 overflow-y-auto pr-1">
                <li v-for="item in dashboardFeed" :key="item.id">
                  <div v-if="item.kind === 'activity'" class="flex items-start gap-2">
                    <span class="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-ink-700/70 text-mist-300">
                      <Icon :name="item.text.startsWith('changed status') ? 'arrowRight' : item.text.startsWith('created') ? 'plus' : 'edit'" :size="11" />
                    </span>
                    <div class="min-w-0 flex-1">
                      <p class="text-[11px] leading-snug text-mist-300">
                        <span class="font-medium text-mist-200">{{ principalName(item.authorId) }}</span>
                        {{ item.text }}
                      </p>
                      <button
                        type="button"
                        class="mt-0.5 block max-w-full truncate text-[11px] text-brand-400 hover:underline"
                        :title="taskTitle(item.taskId)"
                        @click="openDashboardTask(item.taskId)"
                      >
                        {{ taskTitle(item.taskId) }}
                      </button>
                      <p class="mt-0.5 text-[10px] text-mist-400/80">{{ relativeTime(item.createdAt) }}</p>
                    </div>
                  </div>
                  <div v-else class="rounded-lg border border-ink-700 bg-ink-800/60 px-3 py-2">
                    <div class="mb-1 flex items-center gap-2">
                      <Avatar :name="principalName(item.authorId)" :seed="item.authorId" :size="18" />
                      <span class="min-w-0 flex-1 truncate text-[11px] font-medium text-mist-200">{{ principalName(item.authorId) }} commented</span>
                      <span class="shrink-0 text-[10px] text-mist-400">{{ relativeTime(item.createdAt) }}</span>
                    </div>
                    <button
                      type="button"
                      class="mb-1 block max-w-full truncate text-[10px] text-brand-400 hover:underline"
                      :title="taskTitle(item.taskId)"
                      @click="openDashboardTask(item.taskId)"
                    >
                      {{ taskTitle(item.taskId) }}
                    </button>
                    <div class="max-h-[80px] overflow-hidden">
                      <MarkdownContent :source="item.body" class="text-[11px]" />
                    </div>
                  </div>
                </li>
              </ul>
              <p v-else-if="!activityLoading" class="py-8 text-center text-xs text-mist-400">No recent activity.</p>
            </section>
          </div>

          <!-- Breakdown + side panels -->
          <div class="grid grid-cols-1 gap-4 xl:grid-cols-3">
            <div class="space-y-4 xl:col-span-2">
              <!-- By status -->
              <section class="card p-4">
                <div class="mb-3 flex items-center justify-between gap-2">
                  <h2 class="text-sm font-semibold text-mist-100">Tasks by status</h2>
                  <span class="text-[11px] text-mist-400">{{ stats.tasks_total }} total</span>
                </div>
                <div
                  v-if="statusWorkloadSegments.length"
                  class="mb-3 flex h-3 w-full overflow-hidden rounded-full bg-ink-700/60"
                  role="img"
                  aria-label="Workload by status"
                >
                  <span
                    v-for="row in statusWorkloadSegments"
                    :key="row.name"
                    class="h-full"
                    :style="{ width: row.widthPct.toFixed(2) + '%', backgroundColor: statusStyle(row.name).color }"
                    :title="`${row.label}: ${row.count} (${Math.round((row.count / stats.tasks_total) * 100)}%)`"
                  ></span>
                </div>
                <div v-if="statusRows.length === 0" class="py-6 text-center text-xs text-mist-400">No tasks yet.</div>
                <ul v-else class="space-y-1.5">
                  <li v-for="row in statusRows" :key="row.name">
                    <button
                      type="button"
                      class="group flex w-full items-center gap-3 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-ink-750/70"
                      :disabled="row.count === 0"
                      :title="row.count > 0 ? `View ${row.count} task${row.count === 1 ? '' : 's'} in ${row.label}` : `${row.label}: no tasks`"
                      @click="openStatus(row.name)"
                    >
                      <StatusPill :status="row.name" size="sm" class="w-[128px] shrink-0 justify-start" />
                      <span class="relative hidden h-2 min-w-0 flex-1 overflow-hidden rounded-full bg-ink-700/70 sm:block">
                        <span
                          class="absolute inset-y-0 left-0 rounded-full transition-all"
                          :style="{ width: Math.round((row.count / statusMax) * 100) + '%', backgroundColor: statusStyle(row.name).color }"
                        ></span>
                      </span>
                      <span class="w-8 shrink-0 text-right text-[13px] font-semibold text-mist-100 tabular-nums">{{ row.count }}</span>
                      <span
                        v-if="row.wipLimit != null"
                        class="chip shrink-0 bg-ink-700/70 text-mist-400 ring-1 ring-ink-600"
                        :title="`WIP limit ${row.wipLimit}`"
                        >WIP {{ row.wipLimit }}</span
                      >
                      <Icon
                        name="chevronRight"
                        :size="14"
                        class="shrink-0 text-mist-400 opacity-0 transition-opacity group-hover:opacity-100"
                        :class="row.count === 0 ? 'invisible' : ''"
                      />
                    </button>
                  </li>
                </ul>
              </section>

              <!-- By priority -->
              <section class="card p-4">
                <div class="mb-3 flex items-center justify-between gap-2">
                  <h2 class="text-sm font-semibold text-mist-100">Tasks by priority</h2>
                  <span class="text-[11px] text-mist-400">Derived from task priority field</span>
                </div>
                <ul class="space-y-1.5">
                  <li v-for="row in priorityRows" :key="row.value" class="flex items-center gap-3 px-2 py-1">
                    <span class="w-[92px] shrink-0">
                      <PriorityBadge :value="row.value" />
                    </span>
                    <span class="relative hidden h-2 min-w-0 flex-1 overflow-hidden rounded-full bg-ink-700/70 sm:block">
                      <span
                        class="absolute inset-y-0 left-0 rounded-full transition-all"
                        :style="{ width: Math.round((row.count / priorityMax) * 100) + '%', backgroundColor: row.color }"
                      ></span>
                    </span>
                    <span class="w-8 shrink-0 text-right text-[13px] font-semibold text-mist-100 tabular-nums">{{ row.count }}</span>
                  </li>
                </ul>
              </section>
            </div>

            <!-- Right column -->
            <div class="space-y-4">
              <!-- Active project info -->
              <section class="card p-4">
                <h2 class="mb-3 text-sm font-semibold text-mist-100">Active project</h2>
                <div class="flex items-start gap-3">
                  <span
                    class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl text-sm font-bold text-white"
                    :style="{ backgroundColor: projectColor(project.id) }"
                  >
                    {{ (project.name || 'P').slice(0, 1).toUpperCase() }}
                  </span>
                  <div class="min-w-0">
                    <p class="truncate text-sm font-semibold text-mist-100">{{ project.name }}</p>
                    <p class="mt-0.5 text-xs leading-relaxed text-mist-400">
                      {{ project.description?.trim() || 'No description' }}
                    </p>
                  </div>
                </div>
                <dl class="mt-4 space-y-2 text-xs">
                  <div class="flex items-center justify-between gap-3">
                    <dt class="text-mist-400">Workspace</dt>
                    <dd class="truncate text-mist-200">{{ activeWorkspaceName }}</dd>
                  </div>
                  <div class="flex items-center justify-between gap-3">
                    <dt class="text-mist-400">Workflow</dt>
                    <dd class="text-right text-mist-200">
                      <template v-if="activeWorkflow">
                        {{ activeWorkflow.name }} · v{{ activeWorkflow.version }}
                        <span class="block text-[11px] text-mist-400">
                          {{ activeWorkflow.definition.states.length }} states ·
                          {{ activeWorkflow.definition.transitions.length }} transitions
                        </span>
                      </template>
                      <template v-else-if="workflowEntry?.status === 'missing'">
                        <span class="text-amber-300">Not configured</span>
                      </template>
                      <template v-else-if="workflowEntry?.status === 'error'">
                        <span class="text-red-300">Unavailable</span>
                      </template>
                      <template v-else>Loading…</template>
                    </dd>
                  </div>
                  <div class="flex items-center justify-between gap-3">
                    <dt class="text-mist-400">Created</dt>
                    <dd class="text-mist-200">{{ formatDate(project.created_at, { withYear: true }) }}</dd>
                  </div>
                  <div class="flex items-center justify-between gap-3">
                    <dt class="text-mist-400">Updated</dt>
                    <dd class="text-mist-200">{{ formatDateTime(project.updated_at) }}</dd>
                  </div>
                  <div class="flex items-center justify-between gap-3">
                    <dt class="text-mist-400">Signed in as</dt>
                    <dd class="truncate text-mist-200">{{ me?.principal.display_name }}</dd>
                  </div>
                </dl>
                <div v-if="workflowEntry?.status === 'missing'" class="mt-3">
                  <button type="button" class="btn btn-primary btn-sm w-full" :disabled="creatingWorkflow" @click="setupWorkflow">
                    <Spinner v-if="creatingWorkflow" :size="13" />
                    <Icon v-else name="bolt" :size="14" />
                    {{ creatingWorkflow ? 'Creating…' : 'Create default workflow' }}
                  </button>
                </div>
              </section>

              <!-- Quick links -->
              <section class="card p-4">
                <h2 class="mb-3 text-sm font-semibold text-mist-100">Quick links</h2>
                <div class="grid grid-cols-2 gap-2">
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="openList">
                    <Icon name="list" :size="14" /> Open List
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="openBoard">
                    <Icon name="board" :size="14" /> Open Board
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="goTo('/memory')">
                    <Icon name="memory" :size="14" /> Memory
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="goTo('/queues')">
                    <Icon name="queues" :size="14" /> Queues
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="goTo('/audit')">
                    <Icon name="audit" :size="14" /> Audit
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm justify-start" @click="goTo('/agents')">
                    <Icon name="agent" :size="14" /> Agents
                  </button>
                </div>
                <p class="mt-3 text-[11px] text-mist-400">
                  {{ principals.length }} principal{{ principals.length === 1 ? '' : 's' }} in this organization
                </p>
              </section>
            </div>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>
