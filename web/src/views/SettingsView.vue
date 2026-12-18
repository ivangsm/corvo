<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Avatar from '../components/Avatar.vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import Spinner from '../components/Spinner.vue'
import { errorDetail, errorText } from '../lib/api'
import { copyToClipboard, formatDate, formatDateTime, projectColor, relativeTime, shortId } from '../lib/format'
import { navigate } from '../lib/router'
import {
  activeProjectId,
  activeWorkspaceId,
  createProject,
  createWorkspace,
  loadProjects,
  loadWorkspaces,
  logout,
  me,
  principals,
  projects,
  projectsError,
  refreshDirectory,
  selectWorkspace,
  workspaces,
  workspacesError,
} from '../lib/store'
import { goTo } from '../lib/nav'
import { toastError, toastSuccess } from '../lib/toast'

const refreshing = ref(false)
const orgCopied = ref(false)

/* ----------------------------- Create workspace --------------------------- */

const wsName = ref('')
const wsPending = ref(false)
const wsError = ref('')
const wsInputRef = ref<HTMLInputElement | null>(null)

async function submitWorkspace() {
  if (wsPending.value) return
  const name = wsName.value.trim()
  if (!name) {
    wsError.value = 'Workspace name is required.'
    wsInputRef.value?.focus()
    return
  }
  wsPending.value = true
  wsError.value = ''
  try {
    const ws = await createWorkspace(name)
    wsName.value = ''
    initProjWorkspace()
    toastSuccess('Workspace created', ws.name)
  } catch (err) {
    wsError.value = errorText(err, 'Could not create workspace')
    toastError(wsError.value, errorDetail(err))
  } finally {
    wsPending.value = false
  }
}

/* ------------------------------ Create project ----------------------------- */

const projWorkspaceId = ref('')
const projName = ref('')
const projDescription = ref('')
const projPending = ref(false)
const projError = ref('')
const projInputRef = ref<HTMLInputElement | null>(null)

const projectWorkspaceOptions = computed(() => workspaces.value)
const canCreateProject = computed(() => projectWorkspaceOptions.value.length > 0)

function initProjWorkspace() {
  const list = projectWorkspaceOptions.value
  if (!list.length) {
    projWorkspaceId.value = ''
    return
  }
  if (!list.some((w) => w.id === projWorkspaceId.value)) {
    projWorkspaceId.value = list.some((w) => w.id === activeWorkspaceId.value) ? activeWorkspaceId.value : list[0].id
  }
}

async function submitProject() {
  if (projPending.value) return
  if (!projWorkspaceId.value) {
    projError.value = 'Select a workspace for the project.'
    return
  }
  const name = projName.value.trim()
  if (!name) {
    projError.value = 'Project name is required.'
    projInputRef.value?.focus()
    return
  }
  projPending.value = true
  projError.value = ''
  try {
    const result = await createProject({
      workspaceId: projWorkspaceId.value,
      name,
      description: projDescription.value,
    })
    projName.value = ''
    projDescription.value = ''
    if (result.workflowCreated) {
      toastSuccess('Project created', `${result.project.name} · default workflow ready`)
    }
    initProjWorkspace()
  } catch (err) {
    projError.value = errorText(err, 'Could not create project')
    toastError(projError.value, errorDetail(err))
  } finally {
    projPending.value = false
  }
}

/* -------------------------------- Helpers --------------------------------- */

function workspaceNameOf(id: string): string {
  const ws = workspaces.value.find((w) => w.id === id)
  return ws ? ws.name : 'Workspace ' + shortId(id)
}

function projectsInWorkspace(id: string): number {
  return projects.value.filter((p) => p.workspace_id === id).length
}

function switchToWorkspace(id: string) {
  if (id === activeWorkspaceId.value) return
  selectWorkspace(id)
  const ws = workspaces.value.find((w) => w.id === id)
  toastSuccess('Active workspace changed', ws?.name ?? shortId(id))
}

function openProject(id: string) {
  // The route watcher syncs activeProjectId and loads project data for the URL project.
  navigate('/tasks', { project: id })
}

async function refreshAll() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await refreshDirectory()
    initProjWorkspace()
  } finally {
    refreshing.value = false
  }
}

async function copyOrgId() {
  const id = me.value?.principal.org_id
  if (!id) return
  const ok = await copyToClipboard(id)
  if (ok) {
    orgCopied.value = true
    toastSuccess('Organization ID copied')
    window.setTimeout(() => {
      orgCopied.value = false
    }, 2000)
  } else {
    toastError('Could not copy automatically', 'Select the organization ID and copy it manually.')
  }
}

function retryWorkspaces() {
  void loadWorkspaces()
}

function retryProjects() {
  void loadProjects()
}

onMounted(() => {
  initProjWorkspace()
  void refreshAll()
})

const profile = computed(() => me.value?.principal ?? null)
const tokenMeta = computed(() => me.value?.token ?? null)
const kindLabel = computed(() => (profile.value?.kind === 'agent' ? 'Agent' : 'Human'))
</script>

<template>
  <div class="h-full overflow-y-auto">
    <div class="mx-auto max-w-6xl px-5 py-5">
      <!-- Header -->
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 class="flex items-center gap-2 text-xl font-bold tracking-tight text-mist-100">
            <Icon name="settings" :size="20" class="text-brand-400" /> Settings
          </h1>
          <p class="mt-1 text-[13px] text-mist-400">
            Your session, organization workspaces and projects.
          </p>
        </div>
        <button type="button" class="btn btn-secondary btn-sm" :disabled="refreshing" title="Reload workspaces, projects and principals" @click="refreshAll">
          <Spinner v-if="refreshing" :size="13" />
          <Icon v-else name="refresh" :size="14" />
          Refresh
        </button>
      </div>

      <div class="mt-5 grid grid-cols-1 gap-4 lg:grid-cols-2">
        <!-- Left column -->
        <div class="space-y-4">
          <!-- Profile & organization -->
          <section class="card p-5">
            <h2 class="mb-3 text-sm font-semibold text-mist-100">Account &amp; organization</h2>
            <div v-if="profile" class="flex items-start gap-3">
              <Avatar :name="profile.display_name" :seed="profile.id" :size="46" />
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <h3 class="truncate text-[15px] font-semibold text-mist-100">{{ profile.display_name }}</h3>
                  <span
                    class="chip ring-1"
                    :class="
                      profile.kind === 'agent'
                        ? 'bg-brand-500/15 text-brand-400 ring-brand-500/30'
                        : 'bg-sky-500/15 text-sky-300 ring-sky-500/30'
                    "
                  >{{ kindLabel }}</span>
                  <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ profile.role || 'member' }}</span>
                </div>
                <p class="mt-0.5 truncate text-xs text-mist-400">{{ profile.email || 'No email on file' }}</p>
                <p class="mt-1 text-[11px] text-mist-400">
                  Principal <code class="font-mono text-mist-300">{{ shortId(profile.id) }}</code> · status {{ profile.status || 'active' }}
                </p>
              </div>
            </div>

            <dl class="mt-4 space-y-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-3 text-xs">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <dt class="text-mist-400">Organization ID</dt>
                <dd class="flex min-w-0 items-center gap-1.5">
                  <code class="truncate font-mono text-[11px] text-mist-200">{{ profile?.org_id || '—' }}</code>
                  <button
                    type="button"
                    class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 hover:bg-ink-700 hover:text-mist-100"
                    :aria-label="orgCopied ? 'Organization ID copied' : 'Copy organization ID'"
                    :title="orgCopied ? 'Copied' : 'Copy organization ID'"
                    @click="copyOrgId"
                  >
                    <Icon :name="orgCopied ? 'check' : 'copy'" :size="13" />
                  </button>
                </dd>
              </div>
              <div class="flex items-center justify-between gap-3">
                <dt class="text-mist-400">Signed in with token</dt>
                <dd class="min-w-0 truncate text-right text-mist-200">
                  {{ tokenMeta?.label || 'Unnamed token' }}
                  <span v-if="tokenMeta?.token_hint" class="block font-mono text-[11px] text-mist-400">{{ tokenMeta.token_hint }}</span>
                </dd>
              </div>
              <div class="flex items-center justify-between gap-3">
                <dt class="text-mist-400">Token expires</dt>
                <dd class="text-mist-200">{{ tokenMeta?.expires_at ? formatDateTime(tokenMeta.expires_at) : 'Never' }}</dd>
              </div>
              <div class="flex items-center justify-between gap-3">
                <dt class="text-mist-400">Token last used</dt>
                <dd class="text-mist-200" :title="tokenMeta?.last_used_at ? formatDateTime(tokenMeta.last_used_at) : undefined">
                  {{ tokenMeta?.last_used_at ? relativeTime(tokenMeta.last_used_at) : '—' }}
                </dd>
              </div>
            </dl>

            <div class="mt-4 flex flex-wrap items-center gap-2">
              <button type="button" class="btn btn-danger btn-sm" @click="logout">
                <Icon name="logout" :size="14" /> Log out
              </button>
              <span class="text-[11px] text-mist-400">Logging out revokes the session token on the server, clears cookies, and clears cached state from this browser.</span>
            </div>
          </section>

          <!-- Workspaces -->
          <section class="card p-5">
            <div class="mb-3 flex flex-wrap items-center gap-2">
              <h2 class="text-sm font-semibold text-mist-100">Workspaces</h2>
              <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ workspaces.length }}</span>
            </div>

            <ErrorBanner v-if="workspacesError" :message="workspacesError" tone="warning" show-retry @retry="retryWorkspaces" />

            <div v-if="workspaces.length === 0" class="mt-3">
              <EmptyState
                icon="building"
                title="No workspaces yet"
                description="Create a workspace below to group projects, members and agents."
                compact
              />
            </div>
            <ul v-else class="mt-3 space-y-1.5">
              <li
                v-for="w in workspaces"
                :key="w.id"
                class="flex flex-wrap items-center gap-2 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5"
                :class="w.id === activeWorkspaceId ? 'border-brand-500/40' : ''"
              >
                <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-brand-500/15 text-xs font-bold text-brand-400">
                  {{ (w.name || 'W').slice(0, 1).toUpperCase() }}
                </span>
                <div class="min-w-0 flex-1">
                  <p class="truncate text-[13px] font-medium text-mist-100">{{ w.name }}</p>
                  <p class="text-[11px] text-mist-400">
                    {{ projectsInWorkspace(w.id) }} project{{ projectsInWorkspace(w.id) === 1 ? '' : 's' }} · created {{ formatDate(w.created_at, { withYear: true }) }}
                  </p>
                </div>
                <span v-if="w.id === activeWorkspaceId" class="chip bg-brand-500/15 text-brand-400 ring-1 ring-brand-500/30">Active</span>
                <button
                  v-else
                  type="button"
                  class="btn btn-secondary btn-sm"
                  :title="`Switch to workspace ${w.name}`"
                  @click="switchToWorkspace(w.id)"
                >
                  Switch
                </button>
              </li>
            </ul>

            <form class="mt-4 border-t border-ink-700/70 pt-4" @submit.prevent="submitWorkspace">
              <label for="settings-workspace-name" class="label">New workspace</label>
              <div class="flex flex-wrap items-center gap-2">
                <input
                  id="settings-workspace-name"
                  ref="wsInputRef"
                  v-model="wsName"
                  type="text"
                  class="input input-sm min-w-[180px] flex-1"
                  placeholder="Workspace name"
                  maxlength="120"
                  autocomplete="off"
                  :disabled="wsPending"
                />
                <button type="submit" class="btn btn-primary btn-sm" :disabled="wsPending || !wsName.trim()">
                  <Spinner v-if="wsPending" :size="13" />
                  <Icon v-else name="plus" :size="14" />
                  Create workspace
                </button>
              </div>
              <p v-if="wsError" class="mt-2 text-xs text-red-300" role="alert">{{ wsError }}</p>
            </form>
          </section>
        </div>

        <!-- Right column -->
        <div class="space-y-4">
          <!-- Projects -->
          <section class="card p-5">
            <div class="mb-3 flex flex-wrap items-center gap-2">
              <h2 class="text-sm font-semibold text-mist-100">Projects</h2>
              <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ projects.length }}</span>
              <span class="ml-auto hidden text-[11px] text-mist-400 sm:inline">Project list across all workspaces</span>
            </div>

            <ErrorBanner v-if="projectsError" :message="projectsError" tone="warning" show-retry @retry="retryProjects" />

            <div v-if="projects.length === 0" class="mt-3">
              <EmptyState
                icon="folder"
                title="No projects yet"
                description="Create a project below. A default workflow (Todo → In Progress → In Review → Done) is set up automatically."
                compact
              />
            </div>
            <ul v-else class="mt-3 max-h-[380px] space-y-1.5 overflow-y-auto pr-1">
              <li
                v-for="p in projects"
                :key="p.id"
                class="flex flex-wrap items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5"
                :class="p.id === activeProjectId ? 'border-brand-500/40' : ''"
              >
                <span
                  class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-xs font-bold text-white"
                  :style="{ backgroundColor: projectColor(p.id) }"
                >
                  {{ (p.name || 'P').slice(0, 1).toUpperCase() }}
                </span>
                <div class="min-w-0 flex-1">
                  <p class="truncate text-[13px] font-medium text-mist-100">{{ p.name }}</p>
                  <p class="truncate text-[11px] text-mist-400">
                    {{ workspaceNameOf(p.workspace_id) }} · created {{ formatDate(p.created_at, { withYear: true }) }}
                    <span v-if="p.description?.trim()"> · {{ p.description }}</span>
                  </p>
                </div>
                <span v-if="p.id === activeProjectId" class="chip bg-brand-500/15 text-brand-400 ring-1 ring-brand-500/30">Active</span>
                <button type="button" class="btn btn-secondary btn-sm" :title="`Open project ${p.name}`" @click="openProject(p.id)">
                  Open <Icon name="chevronRight" :size="13" />
                </button>
              </li>
            </ul>

            <form class="mt-4 space-y-3 border-t border-ink-700/70 pt-4" @submit.prevent="submitProject">
              <p class="text-xs font-semibold text-mist-200">New project</p>
              <div v-if="!canCreateProject" class="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                Create a workspace first, then add a project.
              </div>
              <div v-else>
                <label for="settings-project-workspace" class="label">Workspace</label>
                <select
                  id="settings-project-workspace"
                  v-model="projWorkspaceId"
                  class="input input-sm"
                  :disabled="projPending"
                  @focus="initProjWorkspace"
                >
                  <option v-for="w in projectWorkspaceOptions" :key="w.id" :value="w.id">{{ w.name }}</option>
                </select>
              </div>
              <div>
                <label for="settings-project-name" class="label">Project name</label>
                <input
                  id="settings-project-name"
                  ref="projInputRef"
                  v-model="projName"
                  type="text"
                  class="input input-sm"
                  placeholder="Project name"
                  maxlength="160"
                  autocomplete="off"
                  :disabled="projPending || !canCreateProject"
                />
              </div>
              <div>
                <label for="settings-project-description" class="label">Description <span class="normal-case opacity-60">(optional)</span></label>
                <input
                  id="settings-project-description"
                  v-model="projDescription"
                  type="text"
                  class="input input-sm"
                  placeholder="What is this project about?"
                  :disabled="projPending || !canCreateProject"
                />
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <button type="submit" class="btn btn-primary btn-sm" :disabled="projPending || !canCreateProject || !projName.trim()">
                  <Spinner v-if="projPending" :size="13" />
                  <Icon v-else name="plus" :size="14" />
                  {{ projPending ? 'Creating…' : 'Create project' }}
                </button>
                <span class="text-[11px] text-mist-400">Includes the default 4-state workflow.</span>
              </div>
              <p v-if="projError" class="text-xs text-red-300" role="alert">{{ projError }}</p>
            </form>
          </section>

          <!-- Shortcuts -->
          <section class="card p-5">
            <h2 class="mb-3 text-sm font-semibold text-mist-100">Related settings &amp; tools</h2>
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <button type="button" class="flex items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-left transition-colors hover:border-ink-600 hover:bg-ink-750" @click="goTo('/agents')">
                <span class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-brand-500/15 text-brand-400"><Icon name="agent" :size="16" /></span>
                <span class="min-w-0">
                  <span class="block text-[13px] font-medium text-mist-100">Agents &amp; tokens</span>
                  <span class="block truncate text-[11px] text-mist-400">{{ principals.length }} principal{{ principals.length === 1 ? '' : 's' }} · issue or revoke tokens</span>
                </span>
              </button>
              <button type="button" class="flex items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-left transition-colors hover:border-ink-600 hover:bg-ink-750" @click="goTo('/queues')">
                <span class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-amber-500/15 text-amber-300"><Icon name="queues" :size="16" /></span>
                <span class="min-w-0">
                  <span class="block text-[13px] font-medium text-mist-100">Queues</span>
                  <span class="block truncate text-[11px] text-mist-400">Conflicts, confirmations, reviews, lessons</span>
                </span>
              </button>
              <button type="button" class="flex items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-left transition-colors hover:border-ink-600 hover:bg-ink-750" @click="goTo('/audit')">
                <span class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-emerald-500/15 text-emerald-300"><Icon name="audit" :size="16" /></span>
                <span class="min-w-0">
                  <span class="block text-[13px] font-medium text-mist-100">Audit &amp; outbox</span>
                  <span class="block truncate text-[11px] text-mist-400">Verify the hash chain and browse outbox events</span>
                </span>
              </button>
              <button type="button" class="flex items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-left transition-colors hover:border-ink-600 hover:bg-ink-750" @click="goTo('/memory')">
                <span class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-sky-500/15 text-sky-300"><Icon name="memory" :size="16" /></span>
                <span class="min-w-0">
                  <span class="block text-[13px] font-medium text-mist-100">Memory</span>
                  <span class="block truncate text-[11px] text-mist-400">Browse, search and edit project memories</span>
                </span>
              </button>
            </div>
          </section>
        </div>
      </div>
    </div>
  </div>
</template>
