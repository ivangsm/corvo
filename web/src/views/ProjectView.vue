<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import BoardView from '../components/BoardView.vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import ListView from '../components/ListView.vue'
import Spinner from '../components/Spinner.vue'
import TagManagerModal from '../components/TagManagerModal.vue'
import TaskDetailDrawer from '../components/TaskDetailDrawer.vue'
import { errorDetail, errorText } from '../lib/api'
import {
  createDefaultWorkflow,
  activeProject,
  activeProjectId,
  activeTasks,
  activeWorkspaceId,
  activeWorkspaceName,
  ensureProjectTags,
  ensureStats,
  ensureTasks,
  ensureWorkflow,
  loadWorkspaceCounts,
  principals,
  projectCount,
  tasksCache,
  workflowCache,
  workspaceProjects,
} from '../lib/store'
import { navigate, setQuery, useRoute } from '../lib/router'
import {
  clearTaskFilters,
  filtersAreActive,
  taskViewState,
  type TaskViewMode,
} from '../lib/taskViewState'
import { openAddTask } from '../lib/taskModal'
import { openProjectModal, openWorkspaceModal } from '../lib/ui'
import {
  formatDate,
  orderedStatuses,
  priorityInfo,
  projectColor,
  shortId,
  statusLabel,
} from '../lib/format'
import { toastError, toastSuccess } from '../lib/toast'
import type { Task, Workflow } from '../lib/types'

const { route } = useRoute()

const VIEW_KEY = 'corvo_view'
const STAR_KEY = 'corvo_starred'

function readViewPreference(): TaskViewMode {
  try {
    const v = window.localStorage.getItem(VIEW_KEY)
    if (v === 'board' || v === 'list') return v
  } catch {
    // ignore
  }
  return 'list'
}

function readStars(): string[] {
  try {
    const raw = window.localStorage.getItem(STAR_KEY)
    const parsed = raw ? (JSON.parse(raw) as unknown) : []
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

const initialQueryView = route.query.view
const view = ref<TaskViewMode>(
  initialQueryView === 'board' || initialQueryView === 'list' ? initialQueryView : readViewPreference(),
)
const listRef = ref<InstanceType<typeof ListView> | null>(null)
const refreshing = ref(false)
const creatingWorkflow = ref(false)
const tagManagerOpen = ref(false)
const starred = ref<string[]>(readStars())

const project = computed(() => activeProject.value)
const projectId = computed(() => activeProjectId.value)
const workflowEntry = computed(() => (projectId.value ? workflowCache[projectId.value] : undefined))
const workflow = computed<Workflow | null>(() => workflowEntry.value?.workflow ?? null)
const workflowMissing = computed(() => workflowEntry.value?.status === 'missing')
const workflowError = computed(() =>
  !workflow.value && workflowEntry.value?.status === 'error' ? workflowEntry.value.error : '',
)
const workflowLoading = computed(
  () => !workflow.value && !workflowMissing.value && (!workflowEntry.value || workflowEntry.value.status === 'idle' || workflowEntry.value.loading),
)
const isStarred = computed(() => !!projectId.value && starred.value.includes(projectId.value))

const taskEntry = computed(() => (projectId.value ? tasksCache[projectId.value] : undefined))
const tasksLoadingInitial = computed(() => {
  const entry = taskEntry.value
  if (!entry) return true
  if (entry.status === 'idle') return true
  return false
})
const tasksError = computed(() =>
  taskEntry.value && taskEntry.value.status === 'error' && taskEntry.value.tasks.length === 0
    ? taskEntry.value.error || 'Failed to load tasks'
    : '',
)
const tasksRefreshing = computed(() => !!taskEntry.value?.loading && taskEntry.value.status === 'ready')

const taskId = computed(() => route.query.task || null)

const workflowStates = computed(() => orderedStatuses(workflow.value, activeTasks.value))

const filtersActive = computed(() => filtersAreActive())

const assigneeOptions = computed(() => {
  const map = new Map<string, string>()
  for (const p of principals.value) {
    map.set(p.id, p.display_name + (p.kind === 'agent' ? ' · agent' : ''))
  }
  for (const t of activeTasks.value) {
    if (t.assignee_principal_id && !map.has(t.assignee_principal_id)) {
      map.set(t.assignee_principal_id, shortId(t.assignee_principal_id))
    }
  }
  return Array.from(map.entries()).map(([id, label]) => ({ id, label }))
})

const statusOptions = computed(() => {
  const list = workflowStates.value.map((s) => ({ name: s.name, label: s.label }))
  if (taskViewState.status && !list.some((s) => s.name === taskViewState.status)) {
    list.push({ name: taskViewState.status, label: statusLabel(taskViewState.status) })
  }
  return list
})

const filteredTasks = computed<Task[]>(() => {
  const q = taskViewState.search.trim().toLowerCase()
  const assignee = taskViewState.assignee
  const priority = taskViewState.priority === '' ? null : Number(taskViewState.priority)
  const status = taskViewState.status
  return activeTasks.value.filter((t) => {
    if (assignee === '__unassigned__') {
      if (t.assignee_principal_id) return false
    } else if (assignee && t.assignee_principal_id !== assignee) {
      return false
    }
    if (priority !== null && priorityInfo(t.priority).value !== priority) return false
    if (status && t.status !== status) return false
    if (q) {
      const hay = `${t.title} ${t.description ?? ''} ${t.status} ${t.id}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

const activeFilterCount = computed(() => {
  let n = 0
  if (taskViewState.search.trim()) n++
  if (taskViewState.assignee) n++
  if (taskViewState.priority !== '') n++
  if (taskViewState.status) n++
  return n
})

const workspaceProjectCount = computed(() => workspaceProjects.value.length)

function switchView(next: TaskViewMode) {
  if (view.value === next) return
  view.value = next
  try {
    window.localStorage.setItem(VIEW_KEY, next)
  } catch {
    // ignore
  }
  setQuery({ view: next })
}

watch(
  () => route.query.view,
  (val) => {
    if (val === 'list' || val === 'board') {
      view.value = val
      try {
        window.localStorage.setItem(VIEW_KEY, val)
      } catch {
        // ignore
      }
    }
  },
)

watch(
  activeProjectId,
  (pid) => {
    clearTaskFilters()
    taskViewState.groupMode = 'status'
    if (pid) {
      void ensureWorkflow(pid).catch(() => undefined)
      void ensureTasks(pid).catch(() => undefined)
      void ensureStats(pid).catch(() => undefined)
      void ensureProjectTags(pid).catch(() => undefined)
    }
    if (activeWorkspaceId.value) void loadWorkspaceCounts(activeWorkspaceId.value)
  },
  { immediate: true },
)

watch(
  () => activeWorkspaceId.value,
  (ws) => {
    if (ws && !activeProjectId.value) void loadWorkspaceCounts(ws)
  },
)

onMounted(() => {
  if (activeWorkspaceId.value) void loadWorkspaceCounts(activeWorkspaceId.value)
})

function toggleStar() {
  const id = projectId.value
  if (!id) return
  starred.value = starred.value.includes(id) ? starred.value.filter((x) => x !== id) : [...starred.value, id]
  try {
    window.localStorage.setItem(STAR_KEY, JSON.stringify(starred.value))
  } catch {
    // ignore
  }
}

function openTask(id: string) {
  setQuery({ task: id })
}

function closeTask() {
  setQuery({ task: undefined })
}

function handleSubtask(task: Task) {
  openAddTask({ parentTaskId: task.id })
}

function openCreateTask() {
  if (!workflow.value) {
    toastError('Create a workflow for this project before adding tasks.')
    return
  }
  openAddTask({})
}

async function refresh() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    const pid = projectId.value
    if (pid) {
      const results = await Promise.allSettled([
        ensureWorkflow(pid, true),
        ensureTasks(pid, true),
        ensureStats(pid, true),
      ])
      const failed = results.find((r): r is PromiseRejectedResult => r.status === 'rejected')
      if (failed) toastError(errorText(failed.reason, 'Could not refresh project data'), errorDetail(failed.reason))
    } else {
      const list = workspaceProjects.value
      const results = await Promise.allSettled(list.map((p) => ensureTasks(p.id, true)))
      const failed = results.find((r): r is PromiseRejectedResult => r.status === 'rejected')
      if (failed) toastError(errorText(failed.reason, 'Could not refresh task counts'), errorDetail(failed.reason))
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
    toastSuccess('Default workflow created', `${wf.name} · v${wf.version} · Todo → In Progress → In Review → Done`)
    await ensureTasks(pid, true).catch(() => undefined)
  } catch (err) {
    toastError(errorText(err, 'Could not create default workflow'), errorDetail(err))
  } finally {
    creatingWorkflow.value = false
  }
}

function retryTasks() {
  if (projectId.value) void ensureTasks(projectId.value, true).catch(() => undefined)
}

function retryWorkflow() {
  if (projectId.value) void ensureWorkflow(projectId.value, true).catch(() => undefined)
}

function openProjectFromOverview(id: string) {
  // Reuse the task-view route and select the project (persisted in URL + localStorage).
  navigate('/tasks', { project: id, view: view.value })
}

function newProject() {
  if (!activeWorkspaceId.value && workspaceProjects.value.length === 0 && !projectId.value) {
    openWorkspaceModal()
    return
  }
  openProjectModal()
}

function projectTaskCountLabel(id: string): string {
  const n = projectCount(id)
  if (n === null) {
    const entry = tasksCache[id]
    if (entry && entry.status === 'error') return 'Task count unavailable'
    return ''
  }
  return `${n} task${n === 1 ? '' : 's'}`
}

function projectLoading(id: string): boolean {
  const entry = tasksCache[id]
  return !entry || (entry.loading && entry.status === 'idle')
}

function projectCountError(id: string): boolean {
  const entry = tasksCache[id]
  return !!entry && entry.status === 'error' && entry.tasks.length === 0
}
</script>

<template>
  <div class="flex h-full flex-col">
    <!-- ============================ All Tasks overview ============================ -->
    <template v-if="!project">
      <div class="min-h-0 flex-1 overflow-y-auto">
        <div class="mx-auto max-w-5xl px-5 py-6">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
              <p class="flex items-center gap-1.5 text-xs text-mist-400">
                <Icon name="building" :size="13" />
                <span>{{ activeWorkspaceName }}</span>
                <Icon name="chevronRight" :size="12" />
                <span class="text-mist-300">All Tasks</span>
              </p>
              <h1 class="mt-1.5 text-xl font-bold tracking-tight text-mist-100">All Tasks - {{ activeWorkspaceName }}</h1>
              <p class="mt-1 text-[13px] text-mist-400">
                Every project in this workspace at a glance.
                <span v-if="workspaceProjectCount">{{ workspaceProjectCount }} project{{ workspaceProjectCount === 1 ? '' : 's' }}.</span>
              </p>
            </div>
            <div class="flex items-center gap-2">
              <button
                type="button"
                class="btn btn-ghost btn-sm"
                :disabled="refreshing"
                title="Refresh task counts"
                aria-label="Refresh task counts"
                @click="refresh"
              >
                <Spinner v-if="refreshing" :size="14" />
                <Icon v-else name="refresh" :size="15" />
              </button>
              <button type="button" class="btn btn-secondary btn-sm" @click="openWorkspaceModal">
                <Icon name="building" :size="14" /> New Workspace
              </button>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="!activeWorkspaceId && workspaceProjectCount === 0"
                :title="!activeWorkspaceId ? 'Create a workspace first' : 'Create a project'"
                @click="newProject"
              >
                <Icon name="plus" :size="14" /> New Project
              </button>
            </div>
          </div>

          <div v-if="workspaceProjects.length === 0" class="mt-8">
            <EmptyState
              icon="folder"
              title="No projects in this workspace yet"
              description="Create your first project to start organizing tasks with a List and Board view. A default workflow is set up automatically."
            >
              <button type="button" class="btn btn-primary btn-sm" @click="newProject">
                <Icon name="plus" :size="14" /> New Project
              </button>
              <button type="button" class="btn btn-secondary btn-sm" @click="openWorkspaceModal">
                <Icon name="building" :size="14" /> New Workspace
              </button>
            </EmptyState>
          </div>

          <div v-else class="mt-6 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <button
              v-for="p in workspaceProjects"
              :key="p.id"
              type="button"
              class="group flex flex-col rounded-xl border border-ink-700/80 bg-ink-850/70 p-4 text-left transition-all hover:border-brand-500/50 hover:bg-ink-800 hover:shadow-[0_10px_30px_rgba(0,0,0,0.35)]"
              :aria-label="`Open project ${p.name}`"
              @click="openProjectFromOverview(p.id)"
            >
              <div class="flex items-start gap-3">
                <span
                  class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl text-sm font-bold text-white shadow-sm"
                  :style="{ backgroundColor: projectColor(p.id) }"
                  aria-hidden="true"
                >
                  {{ (p.name || 'P').slice(0, 1).toUpperCase() }}
                </span>
                <div class="min-w-0 flex-1">
                  <h3 class="truncate text-sm font-semibold text-mist-100 group-hover:text-white">{{ p.name }}</h3>
                  <p class="mt-0.5 line-clamp-2 text-xs leading-relaxed text-mist-400">
                    {{ p.description?.trim() || 'No description' }}
                  </p>
                </div>
                <Icon name="chevronRight" :size="16" class="mt-1 shrink-0 text-mist-400 transition-transform group-hover:translate-x-0.5 group-hover:text-brand-400" />
              </div>
              <div class="mt-4 flex items-center gap-2 text-[11px] text-mist-400">
                <span
                  v-if="projectLoading(p.id)"
                  class="inline-flex items-center gap-1.5 rounded-md bg-ink-700/60 px-1.5 py-0.5"
                >
                  <Spinner :size="11" /> Loading tasks…
                </span>
                <span
                  v-else-if="projectCountError(p.id)"
                  class="inline-flex items-center gap-1 rounded-md bg-red-500/10 px-1.5 py-0.5 text-red-300"
                >
                  <Icon name="alertTriangle" :size="11" /> Count unavailable
                </span>
                <span v-else class="rounded-md bg-ink-700/60 px-1.5 py-0.5 font-medium text-mist-300 tabular-nums">
                  {{ projectTaskCountLabel(p.id) }}
                </span>
                <span class="ml-auto">Created {{ formatDate(p.created_at, { withYear: true }) }}</span>
              </div>
            </button>
          </div>
        </div>
      </div>
    </template>

    <!-- ============================ Project workspace ============================ -->
    <template v-else>
      <!-- Header -->
      <header class="shrink-0 border-b border-ink-700/70 bg-ink-900/60 px-5 pt-3 pb-3">
        <div class="flex items-center justify-between gap-3">
          <p class="flex min-w-0 items-center gap-1.5 text-xs text-mist-400">
            <Icon name="building" :size="13" class="shrink-0" />
            <span class="truncate">{{ activeWorkspaceName }}</span>
            <Icon name="chevronRight" :size="12" class="shrink-0" />
            <span class="truncate text-mist-300">{{ project.name }}</span>
          </p>
          <div class="flex shrink-0 items-center gap-1.5">
            <span v-if="tasksRefreshing" class="flex items-center gap-1.5 text-[11px] text-mist-400">
              <Spinner :size="12" /> Refreshing…
            </span>
            <button
              type="button"
              class="icon-btn h-8 w-8"
              :disabled="refreshing"
              title="Refresh project"
              aria-label="Refresh project"
              @click="refresh"
            >
              <Spinner v-if="refreshing" :size="14" />
              <Icon v-else name="refresh" :size="16" />
            </button>
          </div>
        </div>

        <div class="mt-2 flex flex-wrap items-end justify-between gap-3">
          <div class="flex min-w-0 items-start gap-3">
            <span
              class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl text-sm font-bold text-white shadow-sm"
              :style="{ backgroundColor: projectColor(project.id) }"
              aria-hidden="true"
            >
              {{ (project.name || 'P').slice(0, 1).toUpperCase() }}
            </span>
            <div class="min-w-0">
              <div class="flex items-center gap-1.5">
                <h1 class="truncate text-xl font-bold tracking-tight text-mist-100">{{ project.name }}</h1>
                <button
                  type="button"
                  class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg transition-colors hover:bg-ink-750"
                  :class="isStarred ? 'text-amber-400' : 'text-mist-400 hover:text-mist-200'"
                  :aria-pressed="isStarred"
                  :aria-label="isStarred ? 'Unstar project' : 'Star project'"
                  :title="isStarred ? 'Unstar project' : 'Star project'"
                  @click="toggleStar"
                >
                  <Icon :name="isStarred ? 'starFilled' : 'star'" :size="17" />
                </button>
              </div>
              <p v-if="project.description?.trim()" class="mt-0.5 max-w-2xl text-xs leading-relaxed text-mist-400">
                {{ project.description }}
              </p>
              <p v-if="workflow" class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-mist-400">
                <span class="rounded-md bg-ink-800 px-1.5 py-0.5 ring-1 ring-ink-700">{{ workflow.name }} · v{{ workflow.version }}</span>
                <span class="rounded-md bg-ink-800 px-1.5 py-0.5 ring-1 ring-ink-700">{{ workflow.definition.states.length }} states</span>
                <span class="rounded-md bg-ink-800 px-1.5 py-0.5 ring-1 ring-ink-700">{{ activeTasks.length }} task{{ activeTasks.length === 1 ? '' : 's' }}</span>
              </p>
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <div
              v-if="workflow"
              class="flex items-center rounded-lg border border-ink-700 bg-ink-850 p-1"
              role="tablist"
              aria-label="Project views"
            >
              <button
                type="button"
                role="tab"
                :aria-selected="view === 'list'"
                class="inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
                :class="view === 'list' ? 'bg-ink-700 text-mist-100 shadow-sm' : 'text-mist-400 hover:text-mist-200'"
                @click="switchView('list')"
              >
                <Icon name="list" :size="14" /> List
              </button>
              <button
                type="button"
                role="tab"
                :aria-selected="view === 'board'"
                class="inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
                :class="view === 'board' ? 'bg-ink-700 text-mist-100 shadow-sm' : 'text-mist-400 hover:text-mist-200'"
                @click="switchView('board')"
              >
                <Icon name="board" :size="14" /> Board
              </button>
            </div>
            <button
              type="button"
              class="btn btn-primary"
              :disabled="!workflow || workflowLoading"
              :title="workflow ? 'Create a new task' : 'Create a workflow first'"
              @click="openCreateTask"
            >
              <Icon name="plus" :size="15" :stroke-width="2.2" /> Add Task
            </button>
          </div>
        </div>
      </header>

      <!-- Toolbar -->
      <div
        v-if="workflow"
        class="flex shrink-0 flex-wrap items-center gap-2 border-b border-ink-700/70 bg-ink-900/40 px-5 py-2.5"
      >
        <!-- Grouping (List view) -->
        <div v-if="view === 'list'" class="flex items-center gap-1.5">
          <span class="text-[11px] font-semibold tracking-wider text-mist-400 uppercase">Group:</span>
          <div class="flex items-center rounded-lg border border-ink-700 bg-ink-850 p-0.5" role="group" aria-label="Group tasks by">
            <button
              type="button"
              class="rounded-md px-2 py-1 text-xs font-medium transition-colors"
              :class="taskViewState.groupMode === 'status' ? 'bg-brand-500/20 text-mist-100 ring-1 ring-brand-500/40' : 'text-mist-400 hover:text-mist-200'"
              :aria-pressed="taskViewState.groupMode === 'status'"
              @click="taskViewState.groupMode = 'status'"
            >
              Status
            </button>
            <button
              type="button"
              class="rounded-md px-2 py-1 text-xs font-medium transition-colors"
              :class="taskViewState.groupMode === 'subtasks' ? 'bg-brand-500/20 text-mist-100 ring-1 ring-brand-500/40' : 'text-mist-400 hover:text-mist-200'"
              :aria-pressed="taskViewState.groupMode === 'subtasks'"
              @click="taskViewState.groupMode = 'subtasks'"
            >
              Subtasks
            </button>
          </div>
        </div>

        <div v-if="view === 'list'" class="mx-0.5 hidden h-5 w-px bg-ink-700 lg:block"></div>

        <!-- Search -->
        <div class="relative min-w-[150px] flex-1 sm:max-w-[220px]">
          <span class="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-mist-400">
            <Icon name="search" :size="14" />
          </span>
          <input
            v-model="taskViewState.search"
            type="text"
            class="input input-sm pr-7 pl-8"
            placeholder="Search tasks…"
            aria-label="Search tasks in this project"
            autocomplete="off"
          />
          <button
            v-if="taskViewState.search"
            type="button"
            class="absolute top-1/2 right-1.5 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded text-mist-400 hover:bg-ink-700 hover:text-mist-100"
            aria-label="Clear task search"
            @click="taskViewState.search = ''"
          >
            <Icon name="x" :size="12" />
          </button>
        </div>

        <!-- Assignee filter -->
        <label class="sr-only" for="filter-assignee">Filter by assignee</label>
        <select id="filter-assignee" v-model="taskViewState.assignee" class="select-sm max-w-[150px]" aria-label="Filter by assignee">
          <option value="">All assignees</option>
          <option value="__unassigned__">Unassigned</option>
          <option v-for="a in assigneeOptions" :key="a.id" :value="a.id">{{ a.label }}</option>
        </select>

        <!-- Priority filter -->
        <label class="sr-only" for="filter-priority">Filter by priority</label>
        <select id="filter-priority" v-model="taskViewState.priority" class="select-sm max-w-[130px]" aria-label="Filter by priority">
          <option value="">All priorities</option>
          <option value="4">Urgent</option>
          <option value="3">High</option>
          <option value="2">Normal</option>
          <option value="1">Low</option>
          <option value="0">None</option>
        </select>

        <!-- Status filter -->
        <label class="sr-only" for="filter-status">Filter by status</label>
        <select id="filter-status" v-model="taskViewState.status" class="select-sm max-w-[150px]" aria-label="Filter by status">
          <option value="">All statuses</option>
          <option v-for="s in statusOptions" :key="s.name" :value="s.name">{{ s.label }}</option>
        </select>

        <button
          v-if="filtersActive"
          type="button"
          class="btn btn-ghost btn-sm text-mist-300"
          title="Clear all filters"
          @click="clearTaskFilters"
        >
          <Icon name="x" :size="13" /> Clear
          <span class="rounded bg-ink-700 px-1 text-[10px] text-mist-300">{{ activeFilterCount }}</span>
        </button>

        <span class="min-w-0 flex-1"></span>

        <!-- Tags manager -->
        <button
          type="button"
          class="btn btn-ghost btn-sm text-mist-300"
          title="Manage project tags"
          @click="tagManagerOpen = true"
        >
          <Icon name="hash" :size="14" /> Tags
        </button>

        <!-- Collapse / expand (List view) -->
        <div v-if="view === 'list'" class="flex items-center gap-0.5">
          <div class="tooltip-wrap">
            <button
              type="button"
              class="icon-btn h-7 w-7"
              aria-label="Collapse all groups"
              title="Collapse all groups"
              @click="listRef?.collapseAll()"
            >
              <Icon name="collapseAll" :size="15" />
            </button>
            <span class="tooltip">Collapse all</span>
          </div>
          <div class="tooltip-wrap">
            <button
              type="button"
              class="icon-btn h-7 w-7"
              aria-label="Expand all groups"
              title="Expand all groups and subtasks"
              @click="listRef?.expandAll()"
            >
              <Icon name="expandAll" :size="15" />
            </button>
            <span class="tooltip">Expand all</span>
          </div>
        </div>
      </div>

      <!-- Content -->
      <div class="min-h-0 flex-1 overflow-hidden">
        <!-- Workflow loading -->
        <div v-if="workflowLoading" class="flex h-full flex-col gap-3 p-5" aria-busy="true">
          <div class="flex items-center gap-2 text-xs text-mist-400">
            <Spinner :size="14" /> Loading workflow…
          </div>
          <div class="skeleton h-9 w-48"></div>
          <div class="skeleton h-8 w-full"></div>
          <div class="skeleton h-8 w-full"></div>
          <div class="skeleton h-8 w-11/12"></div>
        </div>

        <!-- Workflow error -->
        <div v-else-if="workflowError" class="p-5">
          <ErrorBanner :message="`Could not load workflow: ${workflowError}`" show-retry @retry="retryWorkflow" />
        </div>

        <!-- No workflow setup state -->
        <div v-else-if="workflowMissing" class="h-full overflow-y-auto p-5">
          <div class="mx-auto max-w-xl">
            <div class="rounded-2xl border border-ink-700 bg-ink-850/70 p-7 text-center">
              <span class="mx-auto mb-4 flex h-14 w-14 items-center justify-center rounded-2xl border border-brand-500/30 bg-brand-500/10 text-brand-400">
                <Icon name="layers" :size="26" />
              </span>
              <h2 class="text-lg font-semibold text-mist-100">Set up a workflow for {{ project.name }}</h2>
              <p class="mx-auto mt-2 max-w-md text-[13px] leading-relaxed text-mist-400">
                This project doesn't have a workflow yet, so tasks can't be created or moved between statuses.
                Create a default workflow to start with
                <span class="text-mist-200">Todo → In Progress → In Review → Done</span>.
              </p>
              <div class="mt-5 flex flex-wrap items-center justify-center gap-2">
                <button type="button" class="btn btn-primary" :disabled="creatingWorkflow" @click="setupWorkflow">
                  <Spinner v-if="creatingWorkflow" :size="14" />
                  <Icon v-else name="bolt" :size="15" />
                  {{ creatingWorkflow ? 'Creating workflow…' : 'Create default workflow' }}
                </button>
              </div>
              <p class="mt-3 text-[11px] text-mist-400">
                The default workflow allows moving forward and back between adjacent states.
              </p>
            </div>
          </div>
        </div>

        <!-- Project content -->
        <template v-else>
          <!-- Board -->
          <div v-if="view === 'board'" class="h-full pt-3">
            <BoardView
              :project-id="project.id"
              :tasks="filteredTasks"
              :all-tasks="activeTasks"
              :workflow="workflow"
              @open="openTask"
            />
          </div>

          <!-- List -->
          <div v-else class="h-full overflow-y-auto">
            <div class="px-4 pt-3 pb-10">
              <!-- initial loading skeleton -->
              <div v-if="tasksLoadingInitial" aria-busy="true">
                <div class="rounded-xl border border-ink-700/70 bg-ink-900/40">
                  <div class="flex items-center gap-3 border-b border-ink-700 px-4 py-3">
                    <div class="skeleton h-5 w-5 rounded"></div>
                    <div class="skeleton h-5 w-24"></div>
                    <div class="skeleton h-4 w-8"></div>
                  </div>
                  <div v-for="n in 4" :key="n" class="flex items-center gap-3 border-b border-ink-700/40 px-4 py-3">
                    <div class="skeleton h-4 w-4"></div>
                    <div class="skeleton h-4 w-16"></div>
                    <div class="skeleton h-4 flex-1"></div>
                    <div class="skeleton h-6 w-6 rounded-full"></div>
                    <div class="skeleton hidden h-4 w-20 md:block"></div>
                    <div class="skeleton h-4 w-14"></div>
                  </div>
                </div>
              </div>

              <!-- tasks load error -->
              <ErrorBanner v-else-if="tasksError" :message="`Could not load tasks: ${tasksError}`" show-retry @retry="retryTasks" />

              <!-- list groups -->
              <div v-else class="overflow-hidden rounded-xl border border-ink-700/70 bg-ink-900/40">
                <ListView
                  ref="listRef"
                  :key="project.id + ':' + taskViewState.groupMode"
                  :project-id="project.id"
                  :tasks="filteredTasks"
                  :all-tasks="activeTasks"
                  :workflow="workflow"
                  :group-mode="taskViewState.groupMode"
                  :filters-active="filtersActive"
                  @open="openTask"
                  @subtask="handleSubtask"
                  @clear-filters="clearTaskFilters"
                />
              </div>
            </div>
          </div>
        </template>
      </div>

      <!-- Task detail drawer -->
      <TaskDetailDrawer :task-id="taskId" @close="closeTask" @open-task="openTask" />
    </template>
    <TagManagerModal :open="tagManagerOpen" :project-id="projectId" @close="tagManagerOpen = false" />
  </div>
</template>
