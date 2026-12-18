<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import PriorityBadge from '../components/PriorityBadge.vue'
import ProjectSelect from '../components/ProjectSelect.vue'
import Spinner from '../components/Spinner.vue'
import StatusPill from '../components/StatusPill.vue'
import { errorDetail, errorText } from '../lib/api'
import {
  formatDate,
  formatDateTime,
  formatDuration,
  orderedStatuses,
  PRIORITY_FILTER_OPTIONS,
  priorityInfo,
  projectColor,
  statusStyle,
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
  ensureStats,
  ensureTasks,
  ensureWorkflow,
  me,
  principals,
  projects,
  projectsError,
  refreshDirectory,
  statsCache,
  tasksCache,
  workspaces,
  workspaceProjects,
} from '../lib/store'
import { clearTaskFilters, taskViewState } from '../lib/taskViewState'
import { openProjectModal, openWorkspaceModal } from '../lib/ui'
import { goTo } from '../lib/nav'
import { toastError, toastSuccess } from '../lib/toast'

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

function loadForProject(pid: string) {
  if (!pid) return
  void ensureStats(pid).catch(() => undefined)
  void ensureWorkflow(pid).catch(() => undefined)
  void ensureTasks(pid).catch(() => undefined)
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

          <!-- Breakdown + side panels -->
          <div class="grid grid-cols-1 gap-4 xl:grid-cols-3">
            <div class="space-y-4 xl:col-span-2">
              <!-- By status -->
              <section class="card p-4">
                <div class="mb-3 flex items-center justify-between gap-2">
                  <h2 class="text-sm font-semibold text-mist-100">Tasks by status</h2>
                  <span class="text-[11px] text-mist-400">{{ stats.tasks_total }} total</span>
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
