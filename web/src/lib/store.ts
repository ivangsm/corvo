import { computed, reactive, ref, watch } from 'vue'
import * as api from './api'
import { ApiError, errorText } from './api'
import { initRouter, resetRouter, route, setQuery } from './router'
import { toastWarning } from './toast'
import type {
  AgentProfile,
  ListPrincipalsResponse,
  Principal,
  Project,
  ProjectStats,
  SessionResponse,
  Task,
  TaskTag,
  TimeEntry,
  TokenMetadata,
  Workflow,
  Workspace,
} from './types'
import { defaultWorkflowPayload } from './format'

const WS_KEY = 'corvo_workspace'
const PROJECT_KEY = 'corvo_project'
const PROFILES_KEY = 'corvo_agent_profiles'
let bootstrapped = false

function readStorage(key: string): string {
  try {
    return window.localStorage.getItem(key) ?? ''
  } catch {
    return ''
  }
}

function writeStorage(key: string, value: string) {
  try {
    if (value) window.localStorage.setItem(key, value)
    else window.localStorage.removeItem(key)
  } catch {
    // ignore storage failures
  }
}

type WorkflowStatus = 'idle' | 'ready' | 'missing' | 'error'
interface WorkflowCacheEntry {
  status: WorkflowStatus
  workflow: Workflow | null
  error: string
  loading: boolean
}

type TaskStatus = 'idle' | 'ready' | 'error'
interface TaskCacheEntry {
  status: TaskStatus
  tasks: Task[]
  error: string
  loading: boolean
  loadedAt: number
}

type StatsStatus = 'idle' | 'ready' | 'error'
interface StatsCacheEntry {
  status: StatsStatus
  stats: ProjectStats | null
  error: string
  loading: boolean
}

export type SessionStatus = 'loading' | 'authenticated' | 'guest'
export const sessionState = ref<SessionStatus>('loading')
const booting = ref(true)
export const me = ref<SessionResponse | null>(null)
export const loginPending = ref(false)
export const loginError = ref('')
export const sessionNotice = ref('')

export const workspaces = ref<Workspace[]>([])
export const projects = ref<Project[]>([])
export const workspacesError = ref('')
export const projectsError = ref('')

export const principals = ref<Principal[]>([])
export const principalsError = ref('')
export const profilesById = reactive<Record<string, AgentProfile>>({})

export const activeWorkspaceId = ref(readStorage(WS_KEY))
export const activeProjectId = ref(readStorage(PROJECT_KEY))

export const workflowCache = reactive<Record<string, WorkflowCacheEntry>>({})
export const tasksCache = reactive<Record<string, TaskCacheEntry>>({})
export const statsCache = reactive<Record<string, StatsCacheEntry>>({})

type TagsStatus = 'idle' | 'ready' | 'error'
export interface TagsCacheEntry {
  status: TagsStatus
  tags: TaskTag[]
  error: string
  loading: boolean
}
export const tagsCache = reactive<Record<string, TagsCacheEntry>>({})
export const activeTimers = reactive<Record<string, TimeEntry>>({})

const taskInflight = new Map<string, Promise<Task[]>>()
const workflowInflight = new Map<string, Promise<Workflow | null>>()
const statsInflight = new Map<string, Promise<ProjectStats | null>>()
const tagsInflight = new Map<string, Promise<TaskTag[]>>()
const taskReqSeq = new Map<string, number>()
const workflowReqSeq = new Map<string, number>()
const statsReqSeq = new Map<string, number>()
const tagsReqSeq = new Map<string, number>()
let taskSeqCounter = 0
let workflowSeqCounter = 0
let statsSeqCounter = 0
let tagsSeqCounter = 0

function emptyTaskEntry(): TaskCacheEntry {
  return { status: 'idle', tasks: [], error: '', loading: false, loadedAt: 0 }
}

function emptyWorkflowEntry(): WorkflowCacheEntry {
  return { status: 'idle', workflow: null, error: '', loading: false }
}

function emptyStatsEntry(): StatsCacheEntry {
  return { status: 'idle', stats: null, error: '', loading: false }
}

function emptyTagsEntry(): TagsCacheEntry {
  return { status: 'idle', tags: [], error: '', loading: false }
}

export const activeWorkspace = computed<Workspace | null>(
  () => workspaces.value.find((w) => w.id === activeWorkspaceId.value) ?? null,
)

export const activeWorkspaceName = computed<string>(() => {
  if (activeWorkspace.value) return activeWorkspace.value.name
  if (activeWorkspaceId.value) return 'Workspace ' + activeWorkspaceId.value.slice(-6)
  return 'No workspace'
})

export const activeProject = computed<Project | null>(
  () => projects.value.find((p) => p.id === activeProjectId.value) ?? null,
)

export const workspaceProjects = computed<Project[]>(() =>
  projects.value.filter((p) => p.workspace_id === activeWorkspaceId.value),
)

export const activeWorkflowEntry = computed<WorkflowCacheEntry | undefined>(() =>
  activeProjectId.value ? workflowCache[activeProjectId.value] : undefined,
)

export const activeWorkflow = computed<Workflow | null>(() => activeWorkflowEntry.value?.workflow ?? null)

export const activeTasksEntry = computed<TaskCacheEntry | undefined>(() =>
  activeProjectId.value ? tasksCache[activeProjectId.value] : undefined,
)

export const activeTasks = computed<Task[]>(() => activeTasksEntry.value?.tasks ?? [])

export const activeStatsEntry = computed<StatsCacheEntry | undefined>(() =>
  activeProjectId.value ? statsCache[activeProjectId.value] : undefined,
)

export const principalIndex = computed<Map<string, Principal>>(() => {
  const map = new Map<string, Principal>()
  for (const p of principals.value) map.set(p.id, p)
  return map
})

export function principalById(id: string | null | undefined): Principal | undefined {
  if (!id) return undefined
  return principalIndex.value.get(id)
}

export function principalName(id: string | null | undefined): string {
  if (!id) return 'Unknown'
  const p = principalById(id)
  return p ? p.display_name : id
}

export function profileForPrincipal(principal: Principal | null | undefined): AgentProfile | null {
  if (!principal) return null
  return profilesById[principal.id] ?? null
}

export function profileForPrincipalId(id: string | null | undefined): AgentProfile | null {
  if (!id) return null
  return profilesById[id] ?? null
}

function loadCachedProfiles() {
  try {
    const raw = window.localStorage.getItem(PROFILES_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw) as Record<string, AgentProfile>
    if (!parsed || typeof parsed !== 'object') return
    for (const [key, value] of Object.entries(parsed)) {
      if (value && typeof value === 'object' && value.principal_id) profilesById[key] = value
    }
  } catch {
    // ignore corrupted cache
  }
}

function persistProfiles() {
  try {
    window.localStorage.setItem(PROFILES_KEY, JSON.stringify(profilesById))
  } catch {
    // ignore storage failures
  }
}

export function registerProfile(profile: AgentProfile | null | undefined) {
  if (!profile?.principal_id) return
  profilesById[profile.principal_id] = profile
  persistProfiles()
}

export function registerPrincipal(principal: Principal, profile?: AgentProfile | null) {
  const existingIdx = principals.value.findIndex((p) => p.id === principal.id)
  if (existingIdx >= 0) principals.value = principals.value.map((p) => (p.id === principal.id ? principal : p))
  else principals.value = [...principals.value, principal]
  if (profile) registerProfile(profile)
}

export function projectCount(projectId: string): number | null {
  const entry = tasksCache[projectId]
  if (!entry) return null
  if (entry.status === 'ready') return entry.tasks.length
  return null
}

function persistSelection() {
  writeStorage(WS_KEY, activeWorkspaceId.value)
  writeStorage(PROJECT_KEY, activeProjectId.value)
}

/* ------------------------------------------------------------------ */
/* Tasks                                                               */
/* ------------------------------------------------------------------ */

async function fetchAllProjectTasks(projectId: string): Promise<Task[]> {
  const base = `/v1/projects/${encodeURIComponent(projectId)}/tasks`
  const first = await api.apiGet<{ tasks?: Task[]; truncated?: boolean; next_offset?: number | null }>(base)
  const tasks = Array.isArray(first?.tasks) ? [...first.tasks] : []
  if (!first?.truncated || tasks.length === 0) return tasks
  let offset = typeof first.next_offset === 'number' ? first.next_offset : tasks.length
  for (let guard = 0; guard < 100; guard++) {
    const page = await api.apiGet<{ tasks?: Task[]; truncated?: boolean; next_offset?: number | null }>(base, {
      limit: 200,
      offset,
    })
    const pageTasks = Array.isArray(page?.tasks) ? page.tasks : []
    tasks.push(...pageTasks)
    if (!page?.truncated || pageTasks.length === 0) break
    offset = typeof page.next_offset === 'number' ? page.next_offset : offset + pageTasks.length
  }
  return tasks
}

function startTaskFetch(projectId: string): Promise<Task[]> {
  const seq = ++taskSeqCounter
  const prev = tasksCache[projectId] ?? emptyTaskEntry()
  tasksCache[projectId] = { ...prev, loading: true, error: '' }
  const promise = fetchAllProjectTasks(projectId)
    .then((tasks) => {
      tasksCache[projectId] = {
        status: 'ready',
        tasks,
        error: '',
        loading: false,
        loadedAt: Date.now(),
      }
      return tasks
    })
    .catch((err: unknown) => {
      const cur = tasksCache[projectId] ?? emptyTaskEntry()
      tasksCache[projectId] = {
        ...cur,
        status: cur.tasks.length > 0 ? 'ready' : 'error',
        error: errorText(err, 'Failed to load tasks'),
        loading: false,
      }
      throw err
    })
    .finally(() => {
      if (taskReqSeq.get(projectId) === seq) {
        taskReqSeq.delete(projectId)
        taskInflight.delete(projectId)
      }
    })
  taskReqSeq.set(projectId, seq)
  taskInflight.set(projectId, promise)
  return promise
}

export function ensureTasks(projectId: string, force = false): Promise<Task[]> {
  if (!projectId) return Promise.resolve([])
  if (!force) {
    const inflight = taskInflight.get(projectId)
    if (inflight) return inflight
    const cur = tasksCache[projectId]
    if (cur && (cur.status === 'ready' || cur.status === 'error')) return Promise.resolve(cur.tasks)
  }
  return startTaskFetch(projectId)
}

export function applyTask(projectId: string, task: Task) {
  const cur = tasksCache[projectId] ?? emptyTaskEntry()
  const idx = cur.tasks.findIndex((t) => t.id === task.id)
  const tasks = idx >= 0 ? cur.tasks.map((t) => (t.id === task.id ? task : t)) : [...cur.tasks, task]
  tasksCache[projectId] = {
    ...cur,
    status: 'ready',
    tasks,
    error: '',
    loading: false,
    loadedAt: Date.now(),
  }
}

/* ------------------------------------------------------------------ */
/* Workflow                                                            */
/* ------------------------------------------------------------------ */

function startWorkflowFetch(projectId: string): Promise<Workflow | null> {
  const seq = ++workflowSeqCounter
  const prev = workflowCache[projectId] ?? emptyWorkflowEntry()
  workflowCache[projectId] = { ...prev, loading: true, error: '' }
  const promise = api
    .apiGet<Workflow>(`/v1/projects/${encodeURIComponent(projectId)}/workflow`)
    .then((workflow) => {
      workflowCache[projectId] = { status: 'ready', workflow, error: '', loading: false }
      return workflow
    })
    .catch((err: unknown) => {
      if (err instanceof ApiError && err.isNotFound) {
        workflowCache[projectId] = { status: 'missing', workflow: null, error: '', loading: false }
        return null
      }
      const cur = workflowCache[projectId] ?? emptyWorkflowEntry()
      workflowCache[projectId] = {
        ...cur,
        status: cur.workflow ? 'ready' : 'error',
        error: errorText(err, 'Failed to load workflow'),
        loading: false,
      }
      throw err
    })
    .finally(() => {
      if (workflowReqSeq.get(projectId) === seq) {
        workflowReqSeq.delete(projectId)
        workflowInflight.delete(projectId)
      }
    })
  workflowReqSeq.set(projectId, seq)
  workflowInflight.set(projectId, promise)
  return promise
}

export function ensureWorkflow(projectId: string, force = false): Promise<Workflow | null> {
  if (!projectId) return Promise.resolve(null)
  if (!force) {
    const inflight = workflowInflight.get(projectId)
    if (inflight) return inflight
    const cur = workflowCache[projectId]
    if (cur && cur.status !== 'idle') return Promise.resolve(cur.workflow)
  }
  return startWorkflowFetch(projectId)
}

export function setWorkflow(projectId: string, workflow: Workflow) {
  workflowCache[projectId] = { status: 'ready', workflow, error: '', loading: false }
}

export async function createDefaultWorkflow(projectId: string): Promise<Workflow> {
  const workflow = await api.apiPut<Workflow>(
    `/v1/projects/${encodeURIComponent(projectId)}/workflow`,
    defaultWorkflowPayload(),
  )
  setWorkflow(projectId, workflow)
  return workflow
}

/* ------------------------------------------------------------------ */
/* Stats                                                               */
/* ------------------------------------------------------------------ */

function startStatsFetch(projectId: string): Promise<ProjectStats | null> {
  const seq = ++statsSeqCounter
  const prev = statsCache[projectId] ?? emptyStatsEntry()
  statsCache[projectId] = { ...prev, loading: true, error: '' }
  const promise = api
    .apiGet<ProjectStats>(`/v1/projects/${encodeURIComponent(projectId)}/stats`)
    .then((stats) => {
      statsCache[projectId] = { status: 'ready', stats, error: '', loading: false }
      return stats
    })
    .catch((err: unknown) => {
      const cur = statsCache[projectId] ?? emptyStatsEntry()
      statsCache[projectId] = {
        ...cur,
        status: cur.stats ? 'ready' : 'error',
        error: errorText(err, 'Failed to load project stats'),
        loading: false,
      }
      throw err
    })
    .finally(() => {
      if (statsReqSeq.get(projectId) === seq) {
        statsReqSeq.delete(projectId)
        statsInflight.delete(projectId)
      }
    })
  statsReqSeq.set(projectId, seq)
  statsInflight.set(projectId, promise)
  return promise
}

export function ensureStats(projectId: string, force = false): Promise<ProjectStats | null> {
  if (!projectId) return Promise.resolve(null)
  if (!force) {
    const inflight = statsInflight.get(projectId)
    if (inflight) return inflight
    const cur = statsCache[projectId]
    if (cur && cur.status !== 'idle') return Promise.resolve(cur.stats)
  }
  return startStatsFetch(projectId)
}

function startTagsFetch(projectId: string): Promise<TaskTag[]> {
  const seq = ++tagsSeqCounter
  const prev = tagsCache[projectId] ?? emptyTagsEntry()
  tagsCache[projectId] = { ...prev, loading: true, error: '' }
  const promise = api
    .apiGet<{ tags?: TaskTag[] }>(`/v1/projects/${encodeURIComponent(projectId)}/tags`)
    .then((res) => {
      const tags = Array.isArray(res?.tags) ? res.tags : []
      tagsCache[projectId] = { status: 'ready', tags, error: '', loading: false }
      return tags
    })
    .catch((err: unknown) => {
      const cur = tagsCache[projectId] ?? emptyTagsEntry()
      tagsCache[projectId] = {
        ...cur,
        status: cur.tags.length > 0 ? 'ready' : 'error',
        error: errorText(err, 'Failed to load tags'),
        loading: false,
      }
      throw err
    })
    .finally(() => {
      if (tagsReqSeq.get(projectId) === seq) {
        tagsReqSeq.delete(projectId)
        tagsInflight.delete(projectId)
      }
    })
  tagsReqSeq.set(projectId, seq)
  tagsInflight.set(projectId, promise)
  return promise
}

export function ensureProjectTags(projectId: string, force = false): Promise<TaskTag[]> {
  if (!projectId) return Promise.resolve([])
  if (!force) {
    const inflight = tagsInflight.get(projectId)
    if (inflight) return inflight
    const cur = tagsCache[projectId]
    if (cur && (cur.status === 'ready' || cur.status === 'error')) return Promise.resolve(cur.tags)
  }
  return startTagsFetch(projectId)
}

export function setProjectTags(projectId: string, tags: TaskTag[]) {
  tagsCache[projectId] = { status: 'ready', tags, error: '', loading: false }
}

export async function refreshProjectTags(projectId: string): Promise<TaskTag[]> {
  return startTagsFetch(projectId)
}

export async function refreshProject(projectId: string): Promise<void> {
  if (!projectId) return
  await Promise.allSettled([ensureTasks(projectId, true), ensureStats(projectId, true)])
}

export async function refreshActiveProject(): Promise<void> {
  if (activeProjectId.value) await refreshProject(activeProjectId.value)
}

export function loadWorkspaceCounts(workspaceId: string): Promise<void> {
  const list = projects.value.filter((p) => p.workspace_id === workspaceId)
  return Promise.allSettled(list.map((p) => ensureTasks(p.id, false))).then(() => undefined)
}

/* ------------------------------------------------------------------ */
/* Selection                                                           */
/* ------------------------------------------------------------------ */

function loadProjectData(projectId: string) {
  void ensureWorkflow(projectId).catch(() => undefined)
  void ensureTasks(projectId).catch(() => undefined)
  void ensureStats(projectId).catch(() => undefined)
  void ensureProjectTags(projectId).catch(() => undefined)
}

export function selectProject(projectId: string) {
  if (!projectId) {
    activeProjectId.value = ''
    persistSelection()
    setQuery({ project: undefined, task: undefined })
    return
  }
  const project = projects.value.find((p) => p.id === projectId)
  if (!project) return
  const wsChanged = activeWorkspaceId.value !== project.workspace_id
  activeWorkspaceId.value = project.workspace_id
  activeProjectId.value = project.id
  persistSelection()
  if (route.query.project !== project.id) {
    setQuery({ project: project.id, task: undefined })
  }
  if (wsChanged) void loadWorkspaceCounts(project.workspace_id)
  loadProjectData(project.id)
}

export function selectWorkspace(workspaceId: string) {
  if (workspaceId === activeWorkspaceId.value) return
  activeWorkspaceId.value = workspaceId
  const list = projects.value.filter((p) => p.workspace_id === workspaceId)
  const nextProject = list[0]?.id ?? ''
  activeProjectId.value = nextProject
  persistSelection()
  setQuery({ project: nextProject || undefined, task: undefined })
  void loadWorkspaceCounts(workspaceId)
  if (nextProject) loadProjectData(nextProject)
}

function syncFromRoute(pid: string | undefined) {
  if (sessionState.value !== 'authenticated' || booting.value) return
  if (pid === activeProjectId.value) return
  if (!pid) {
    activeProjectId.value = ''
    persistSelection()
    return
  }
  const project = projects.value.find((p) => p.id === pid)
  if (!project) {
    setQuery({ project: activeProjectId.value || undefined }, { replace: true })
    return
  }
  activeProjectId.value = project.id
  activeWorkspaceId.value = project.workspace_id
  persistSelection()
  loadProjectData(project.id)
  void loadWorkspaceCounts(project.workspace_id)
}

function reconcileSelection(initial: boolean) {
  const projectIds = new Set(projects.value.map((p) => p.id))
  const workspaceIds = new Set<string>()
  for (const w of workspaces.value) workspaceIds.add(w.id)
  for (const p of projects.value) workspaceIds.add(p.workspace_id)

  let proj: Project | undefined
  const urlProject = initial ? route.query.project : undefined
  if (urlProject && projectIds.has(urlProject)) {
    proj = projects.value.find((p) => p.id === urlProject)
  }
  if (!proj && activeProjectId.value && projectIds.has(activeProjectId.value)) {
    proj = projects.value.find((p) => p.id === activeProjectId.value)
  }
  if (proj) {
    activeProjectId.value = proj.id
    if (!activeWorkspaceId.value || !workspaceIds.has(activeWorkspaceId.value) || proj.workspace_id !== activeWorkspaceId.value) {
      activeWorkspaceId.value = proj.workspace_id
    }
  } else {
    activeProjectId.value = ''
  }

  if (!activeWorkspaceId.value || !workspaceIds.has(activeWorkspaceId.value)) {
    activeWorkspaceId.value = workspaces.value[0]?.id ?? projects.value[0]?.workspace_id ?? ''
  }

  if (!proj) {
    const wsProjects = projects.value.filter((p) => p.workspace_id === activeWorkspaceId.value)
    const next = wsProjects[0] ?? projects.value[0]
    if (next) {
      activeProjectId.value = next.id
      if (!activeWorkspaceId.value) activeWorkspaceId.value = next.workspace_id
    }
  }

  persistSelection()
  const patch: Record<string, string | undefined> = {}
  if (activeProjectId.value && route.query.project !== activeProjectId.value) patch.project = activeProjectId.value
  if (!activeProjectId.value && route.query.project) patch.project = undefined
  if (Object.keys(patch).length) setQuery(patch, { replace: true })
}

/* ------------------------------------------------------------------ */
/* Directory loaders                                                   */
/* ------------------------------------------------------------------ */

export async function loadWorkspaces(): Promise<void> {
  try {
    const data = await api.apiGet<{ workspaces?: Workspace[] } | Workspace[]>('/v1/workspaces')
    const list = Array.isArray(data) ? data : Array.isArray(data?.workspaces) ? data.workspaces : []
    workspaces.value = list
    workspacesError.value = ''
  } catch (err) {
    workspacesError.value =
      err instanceof ApiError && err.isNotFound
        ? 'Workspace listing is not available on this server yet.'
        : errorText(err, 'Failed to load workspaces')
  }
}

export async function loadProjects(): Promise<void> {
  try {
    const data = await api.apiGet<{ projects?: Project[] }>('/v1/projects')
    projects.value = Array.isArray(data?.projects) ? data.projects : []
    projectsError.value = ''
  } catch (err) {
    projectsError.value = errorText(err, 'Failed to load projects')
  }
}

export async function loadPrincipals(): Promise<void> {
  try {
    const data = await api.apiGet<ListPrincipalsResponse>('/v1/principals')
    const rawList = Array.isArray(data?.principals) ? data.principals : []
    const rawProfiles = Array.isArray(data?.agent_profiles) ? data.agent_profiles : []
    const merged = [...rawList]
    if (me.value?.principal && !merged.some((p) => p.id === me.value!.principal.id)) {
      merged.unshift(me.value.principal)
    }
    principals.value = merged
    principalsError.value = ''
    for (const prof of rawProfiles) registerProfile(prof)
  } catch (err) {
    principalsError.value =
      err instanceof ApiError && err.isNotFound
        ? 'The server does not expose principal listing yet.'
        : errorText(err, 'Failed to load principals')
    const merged: Principal[] = []
    if (me.value?.principal) merged.push(me.value.principal)
    for (const existing of principals.value) {
      if (!merged.some((p) => p.id === existing.id)) merged.push(existing)
    }
    principals.value = merged
  }
}

export async function refreshDirectory(): Promise<void> {
  await Promise.allSettled([loadWorkspaces(), loadProjects(), loadPrincipals()])
}

export async function createWorkspace(name: string): Promise<Workspace> {
  const ws = await api.apiPost<Workspace>('/v1/workspaces', { name })
  workspaces.value = [...workspaces.value.filter((w) => w.id !== ws.id), ws]
  workspacesError.value = ''
  return ws
}

export async function createProject(input: {
  workspaceId: string
  name: string
  description?: string
}): Promise<{ project: Project; workflowCreated: boolean; workflowError?: string }> {
  const body: Record<string, unknown> = { workspace_id: input.workspaceId, name: input.name }
  if (input.description && input.description.trim()) body['description'] = input.description.trim()
  const project = await api.apiPost<Project>('/v1/projects', body)
  projects.value = [...projects.value.filter((p) => p.id !== project.id), project]
  projectsError.value = ''
  if (!workspaces.value.some((w) => w.id === project.workspace_id)) {
    // Workspace listing may be unavailable; synthesize a local entry so the UI can group the project.
    workspaces.value = [
      ...workspaces.value,
      {
        id: project.workspace_id,
        org_id: project.org_id,
        name: 'Workspace ' + project.workspace_id.slice(-6),
        created_at: project.created_at,
        updated_at: project.updated_at,
      },
    ]
  }
  selectProject(project.id)
  let workflowCreated = false
  let workflowError: string | undefined
  try {
    await createDefaultWorkflow(project.id)
    workflowCreated = true
  } catch (err) {
    workflowError = errorText(err, 'Failed to create default workflow')
    workflowCache[project.id] = { status: 'missing', workflow: null, error: '', loading: false }
    toastWarning('Project created, but the default workflow could not be created', workflowError)
  }
  return { project, workflowCreated, workflowError }
}

/* ------------------------------------------------------------------ */
/* Auth / session                                                      */
/* ------------------------------------------------------------------ */

function clearSessionState() {
  api.setCsrfToken('')
  me.value = null
  workspaces.value = []
  projects.value = []
  principals.value = []
  workspacesError.value = ''
  projectsError.value = ''
  principalsError.value = ''
  for (const k of Object.keys(profilesById)) delete profilesById[k]
  writeStorage(PROFILES_KEY, '')
  for (const k of Object.keys(tasksCache)) delete tasksCache[k]
  for (const k of Object.keys(workflowCache)) delete workflowCache[k]
  for (const k of Object.keys(statsCache)) delete statsCache[k]
  for (const k of Object.keys(tagsCache)) delete tagsCache[k]
  for (const k of Object.keys(activeTimers)) delete activeTimers[k]
  taskInflight.clear()
  workflowInflight.clear()
  statsInflight.clear()
  tagsInflight.clear()
  taskReqSeq.clear()
  workflowReqSeq.clear()
  statsReqSeq.clear()
  tagsReqSeq.clear()
  activeWorkspaceId.value = ''
  activeProjectId.value = ''
  writeStorage(WS_KEY, '')
  writeStorage(PROJECT_KEY, '')
}

function applySession(res: SessionResponse) {
  api.setCsrfToken(res.csrf_token)
  me.value = res
  sessionState.value = 'authenticated'
  if (res.agent_profile) registerProfile(res.agent_profile)
}

function handleUnauthorized() {
  if (sessionState.value !== 'authenticated') return
  clearSessionState()
  sessionState.value = 'guest'
  sessionNotice.value = 'Your session has expired. Sign in again.'
  resetRouter()
}

async function loadAllAfterAuth() {
  await Promise.allSettled([loadWorkspaces(), loadProjects(), loadPrincipals()])
  reconcileSelection(true)
  const pid = activeProjectId.value
  const ws = activeWorkspaceId.value
  if (pid) loadProjectData(pid)
  if (ws) void loadWorkspaceCounts(ws)
}

export async function bootstrap(): Promise<void> {
  if (bootstrapped) return
  bootstrapped = true
  initRouter()
  api.setUnauthorizedHandler(handleUnauthorized)
  watch(
    () => route.query.project,
    (pid) => syncFromRoute(pid),
  )
  sessionState.value = 'loading'
  booting.value = true
  loadCachedProfiles()
  try {
    const res = await api.apiRequest<SessionResponse>('/v1/session', {
      method: 'GET',
      handleUnauthorized: false,
    })
    applySession(res)
    await loadAllAfterAuth()
  } catch (err) {
    clearSessionState()
    sessionState.value = 'guest'
    if (!(err instanceof ApiError && err.status === 401)) {
      loginError.value = errorText(err, 'Could not restore your session')
    }
  } finally {
    booting.value = false
  }
}

export async function signIn(rawToken: string): Promise<boolean> {
  const value = rawToken.trim()
  if (!value) {
    loginError.value = 'Enter your API token to continue.'
    return false
  }
  loginPending.value = true
  loginError.value = ''
  sessionNotice.value = ''
  try {
    const res = await api.apiRequest<SessionResponse>('/v1/session', {
      method: 'POST',
      body: { token: value },
      handleUnauthorized: false,
    })
    applySession(res)
    booting.value = true
    await loadAllAfterAuth()
    return sessionState.value === 'authenticated'
  } catch (err) {
    api.setCsrfToken('')
    sessionState.value = 'guest'
    if (err instanceof ApiError && err.status === 401) {
      loginError.value = 'Invalid or expired token. Check the token and try again.'
    } else {
      loginError.value = errorText(err, 'Sign in failed')
    }
    return false
  } finally {
    loginPending.value = false
    booting.value = false
  }
}

export async function logout(): Promise<void> {
  let revokeError: unknown = null
  try {
    await api.apiRequest<void>('/v1/session', {
      method: 'DELETE',
      handleUnauthorized: false,
    })
  } catch (err) {
    revokeError = err
  }
  clearSessionState()
  sessionState.value = 'guest'
  sessionNotice.value = ''
  loginError.value = ''
  resetRouter()
  if (revokeError) {
    console.warn('Failed to revoke session on logout', revokeError)
    toastWarning(
      'Signed out locally, but the server session could not be revoked.',
      errorText(revokeError, 'Session revocation failed'),
    )
  }
}

/* ------------------------------------------------------------------ */
/* Timers                                                              */
/* ------------------------------------------------------------------ */

export async function startTimerForTask(projectId: string, taskId: string, notes: string): Promise<TimeEntry> {
  const body: Record<string, unknown> = { task_id: taskId }
  if (notes.trim()) body['notes'] = notes.trim()
  const entry = await api.apiPost<TimeEntry>(`/v1/projects/${encodeURIComponent(projectId)}/timers/start`, body)
  activeTimers[taskId] = entry
  return entry
}

export async function stopTimerForTask(projectId: string, taskId: string): Promise<TimeEntry | null> {
  const entry = activeTimers[taskId]
  if (!entry) return null
  const stopped = await api.apiPost<TimeEntry>(
    `/v1/projects/${encodeURIComponent(projectId)}/timers/${encodeURIComponent(entry.id)}/stop`,
    {},
  )
  delete activeTimers[taskId]
  return stopped
}

export type { TokenMetadata }
