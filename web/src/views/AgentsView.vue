<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import Avatar from '../components/Avatar.vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import Modal from '../components/Modal.vue'
import Spinner from '../components/Spinner.vue'
import { apiDelete, apiGet, apiPost, apiPut, errorDetail, errorText } from '../lib/api'
import {
  copyToClipboard,
  datetimeLocalToRFC3339,
  formatDate,
  formatDateTime,
  relativeTime,
  shortHash,
} from '../lib/format'
import {
  loadPrincipals,
  principals,
  principalsError,
  profileForPrincipal,
  registerPrincipal,
} from '../lib/store'
import { collectPaginated } from '../lib/pagination'
import { toastError, toastSuccess } from '../lib/toast'
import type { AgentParameters, AgentProfile, IssuedToken, ListPage, Principal, Project, TokenMetadata, TokenScope, Workspace } from '../lib/types'

const enc = encodeURIComponent

const refreshing = ref(false)

/* ------------------------------- Tokens ------------------------------- */

const tokens = ref<TokenMetadata[]>([])
const tokensLoading = ref(false)
const tokensError = ref('')

async function loadTokens() {
  tokensLoading.value = true
  tokensError.value = ''
  try {
    const data = await apiGet<{ tokens?: TokenMetadata[] }>('/v1/tokens')
    tokens.value = Array.isArray(data?.tokens) ? data.tokens : []
  } catch (err) {
    tokensError.value = errorText(err, 'Could not load tokens')
  } finally {
    tokensLoading.value = false
  }
}

const scopeWorkspaces = ref<Workspace[]>([])
const scopeProjects = ref<Project[]>([])
const scopeDirectoryLoading = ref(false)
const scopeDirectoryError = ref('')

async function loadDirectoryPages<T extends { id: string }>(path: string, key: string): Promise<T[]> {
  return collectPaginated<T>(
    async (offset) => {
      const data = await apiGet<Record<string, unknown>>(path, { limit: 200, offset })
      const items = Array.isArray(data?.[key]) ? (data[key] as T[]) : []
      return { items, page: data as Partial<ListPage> }
    },
    (item) => item.id,
  )
}

async function loadScopeDirectory() {
  scopeDirectoryLoading.value = true
  scopeDirectoryError.value = ''
  try {
    const errors: string[] = []
    const [wsRes, prjRes] = await Promise.allSettled([
      loadDirectoryPages<Workspace>('/v1/workspaces', 'workspaces'),
      loadDirectoryPages<Project>('/v1/projects', 'projects'),
    ])
    if (wsRes.status === 'fulfilled') {
      scopeWorkspaces.value = wsRes.value
    } else {
      errors.push(`Workspaces: ${errorText(wsRes.reason, 'Could not load workspaces')}`)
    }
    if (prjRes.status === 'fulfilled') {
      scopeProjects.value = prjRes.value
    } else {
      errors.push(`Projects: ${errorText(prjRes.reason, 'Could not load projects')}`)
    }
    scopeDirectoryError.value = errors.join(' · ')
  } finally {
    scopeDirectoryLoading.value = false
  }
}

async function refreshAll() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await Promise.allSettled([loadPrincipals(), loadTokens(), loadScopeDirectory()])
  } finally {
    refreshing.value = false
  }
}

onMounted(() => {
  void refreshAll()
})

const agentCount = computed(() => principals.value.filter((p) => p.kind === 'agent').length)
const humanCount = computed(() => principals.value.filter((p) => p.kind !== 'agent').length)

function principalNameById(id: string | null | undefined): string {
  if (!id) return 'Unknown principal'
  const p = principals.value.find((x) => x.id === id)
  return p ? p.display_name : shortHash(id, 10, 4)
}

function tokenStatus(token: TokenMetadata): { label: string; cls: string } {
  const status = (token.status || '').toLowerCase()
  if (status === 'active') return { label: 'Active', cls: 'bg-emerald-500/15 text-emerald-300 ring-1 ring-emerald-500/30' }
  if (status === 'revoked') return { label: 'Revoked', cls: 'bg-red-500/15 text-red-300 ring-1 ring-red-500/30' }
  if (status === 'expired') return { label: 'Expired', cls: 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30' }
  return { label: status || 'Unknown', cls: 'bg-ink-700/70 text-mist-300 ring-1 ring-ink-600' }
}

function profileLabel(key: keyof AgentProfile, profile: AgentProfile | null): string {
  if (!profile) return '—'
  const value = profile[key]
  return value === null || value === undefined || value === '' ? '—' : String(value)
}

function modeClass(mode: string | null | undefined): string {
  const m = (mode ?? '').toLowerCase()
  if (m === 'turbo') return 'bg-rose-500/15 text-rose-300 ring-1 ring-rose-500/30'
  if (m === 'auto') return 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
  if (m === 'interactive') return 'bg-sky-500/15 text-sky-300 ring-1 ring-sky-500/30'
  return 'bg-ink-700/70 text-mist-300 ring-1 ring-ink-600'
}

/* --------------------------- Create agent form -------------------------- */

const agentOpen = ref(false)
const agentPending = ref(false)
const agentError = ref('')
const agentForm = reactive({
  displayName: '',
  role: '',
  provider: '',
  model: '',
  modelVersion: '',
  reasoningMode: '',
  reasoningEffort: '',
  temperature: '',
  topP: '',
  harness: '',
  harnessVersion: '',
  clientVersion: '',
  promptTemplateId: '',
  sessionId: '',
  runId: '',
  executionMode: 'interactive',
  metadata: '',
})
const agentNameRef = ref<HTMLInputElement | null>(null)

const AGENT_FIELD_MAX = 128
const AGENT_METADATA_MAX_ENTRIES = 64
const AGENT_METADATA_KEY_MAX = 128
const AGENT_METADATA_VALUE_MAX = 512

function hasControl(value: string): boolean {
  return /[\u0000-\u001F\u007F-\u009F]/.test(value)
}

function runeLength(value: string): number {
  return Array.from(value).length
}

function validateAgentText(label: string, raw: string, required: boolean): string {
  if (hasControl(raw)) return `${label} must not contain control characters.`
  const value = raw.trim()
  if (required && !value) return `${label} is required.`
  if (runeLength(value) > AGENT_FIELD_MAX) return `${label} must be at most ${AGENT_FIELD_MAX} characters.`
  return ''
}

function parseAgentMetadata(raw: string): { value: Record<string, string> | null; error: string } {
  const text = raw.trim()
  if (!text) return { value: null, error: '' }
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return { value: null, error: 'Metadata must be a valid JSON object of string values.' }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { value: null, error: 'Metadata must be a JSON object of string values.' }
  }
  const entries = Object.entries(parsed as Record<string, unknown>)
  if (entries.length > AGENT_METADATA_MAX_ENTRIES) {
    return { value: null, error: `Metadata must have at most ${AGENT_METADATA_MAX_ENTRIES} entries.` }
  }
  const out: Record<string, string> = {}
  for (const [key, value] of entries) {
    if (!key.trim()) return { value: null, error: 'Metadata keys must not be blank.' }
    if (hasControl(key)) return { value: null, error: 'Metadata keys must not contain control characters.' }
    if (runeLength(key) > AGENT_METADATA_KEY_MAX) {
      return { value: null, error: `Metadata keys must be at most ${AGENT_METADATA_KEY_MAX} characters.` }
    }
    if (typeof value !== 'string') {
      return { value: null, error: `Metadata value for "${key}" must be a string.` }
    }
    if (hasControl(value)) return { value: null, error: 'Metadata values must not contain control characters.' }
    if (runeLength(value) > AGENT_METADATA_VALUE_MAX) {
      return { value: null, error: `Metadata values must be at most ${AGENT_METADATA_VALUE_MAX} characters.` }
    }
    out[key] = value
  }
  return { value: out, error: '' }
}

function openAgent() {
  agentForm.displayName = ''
  agentForm.role = ''
  agentForm.provider = ''
  agentForm.model = ''
  agentForm.modelVersion = ''
  agentForm.reasoningMode = ''
  agentForm.reasoningEffort = ''
  agentForm.temperature = ''
  agentForm.topP = ''
  agentForm.harness = ''
  agentForm.harnessVersion = ''
  agentForm.clientVersion = ''
  agentForm.promptTemplateId = ''
  agentForm.sessionId = ''
  agentForm.runId = ''
  agentForm.executionMode = 'interactive'
  agentForm.metadata = ''
  agentError.value = ''
  agentPending.value = false
  agentOpen.value = true
  nextTick(() => agentNameRef.value?.focus())
}

function closeAgent() {
  if (agentPending.value) return
  agentOpen.value = false
}

function buildAgentParameters(): { params: AgentParameters | null; error: string; errorField?: 'name' | 'provider' | 'model' } {
  const nameError = validateAgentText('Display name', agentForm.displayName, true)
  if (nameError) return { params: null, error: nameError, errorField: 'name' }
  const providerError = validateAgentText('Provider', agentForm.provider, true)
  if (providerError) return { params: null, error: providerError, errorField: 'provider' }
  const modelError = validateAgentText('Model', agentForm.model, true)
  if (modelError) return { params: null, error: modelError, errorField: 'model' }

  const optionalFields: Array<[string, string, keyof AgentParameters]> = [
    ['Model version', agentForm.modelVersion, 'model_version'],
    ['Reasoning mode', agentForm.reasoningMode, 'reasoning_mode'],
    ['Reasoning effort', agentForm.reasoningEffort, 'reasoning_effort'],
    ['Harness', agentForm.harness, 'harness'],
    ['Harness version', agentForm.harnessVersion, 'harness_version'],
    ['Client version', agentForm.clientVersion, 'client_version'],
    ['Prompt template ID', agentForm.promptTemplateId, 'prompt_template_id'],
    ['Session ID', agentForm.sessionId, 'session_id'],
    ['Run ID', agentForm.runId, 'run_id'],
  ]
  const params: AgentParameters = {
    provider: agentForm.provider.trim(),
    model: agentForm.model.trim(),
    execution_mode: agentForm.executionMode,
  }
  for (const [label, raw, field] of optionalFields) {
    const err = validateAgentText(label, raw, false)
    if (err) return { params: null, error: err }
    const value = raw.trim()
    if (value) (params as unknown as Record<string, unknown>)[field] = value
  }

  const temperatureRaw = agentForm.temperature.trim()
  if (temperatureRaw) {
    const value = Number(temperatureRaw)
    if (!Number.isFinite(value) || value < 0 || value > 2) {
      return { params: null, error: 'Temperature must be a finite number in [0, 2].' }
    }
    params.temperature = value
  }
  const topPRaw = agentForm.topP.trim()
  if (topPRaw) {
    const value = Number(topPRaw)
    if (!Number.isFinite(value) || value <= 0 || value > 1) {
      return { params: null, error: 'Top P must be a finite number in (0, 1].' }
    }
    params.top_p = value
  }

  const metadata = parseAgentMetadata(agentForm.metadata)
  if (metadata.error) return { params: null, error: metadata.error }
  if (metadata.value) params.metadata = metadata.value
  return { params, error: '' }
}

async function submitAgent() {
  if (agentPending.value) return
  const built = buildAgentParameters()
  if (!built.params) {
    agentError.value = built.error
    if (built.errorField === 'name') agentNameRef.value?.focus()
    return
  }
  const params = built.params
  agentPending.value = true
  agentError.value = ''
  const body: Record<string, unknown> = {
    kind: 'agent',
    display_name: agentForm.displayName.trim(),
    agent_parameters: params,
  }
  if (agentForm.role.trim()) body['role'] = agentForm.role.trim()
  try {
    const res = await apiPost<{ principal: Principal; agent_profile?: AgentProfile }>('/v1/principals', body)
    if (res?.principal) registerPrincipal(res.principal, res.agent_profile ?? null)
    agentOpen.value = false
    toastSuccess('Agent created', res?.principal ? `${res.principal.display_name} · ${params.provider} / ${params.model}` : 'Agent is ready')
    await loadPrincipals()
  } catch (err) {
    agentError.value = errorText(err, 'Could not create agent')
    toastError(agentError.value, errorDetail(err))
  } finally {
    agentPending.value = false
  }
}

/* --------------------------- Create human form -------------------------- */

const humanOpen = ref(false)
const humanPending = ref(false)
const humanError = ref('')
const humanForm = reactive({ displayName: '', email: '', role: '' })
const humanNameRef = ref<HTMLInputElement | null>(null)

function openHuman() {
  humanForm.displayName = ''
  humanForm.email = ''
  humanForm.role = ''
  humanError.value = ''
  humanPending.value = false
  humanOpen.value = true
  nextTick(() => humanNameRef.value?.focus())
}

function closeHuman() {
  if (humanPending.value) return
  humanOpen.value = false
}

async function submitHuman() {
  if (humanPending.value) return
  if (!humanForm.displayName.trim()) {
    humanError.value = 'Display name is required.'
    humanNameRef.value?.focus()
    return
  }
  humanPending.value = true
  humanError.value = ''
  const body: Record<string, unknown> = { kind: 'human', display_name: humanForm.displayName.trim() }
  if (humanForm.email.trim()) body['email'] = humanForm.email.trim()
  if (humanForm.role.trim()) body['role'] = humanForm.role.trim()
  try {
    const res = await apiPost<{ principal: Principal; agent_profile?: AgentProfile }>('/v1/principals', body)
    if (res?.principal) registerPrincipal(res.principal, null)
    humanOpen.value = false
    toastSuccess('Human principal created', res?.principal?.display_name ?? humanForm.displayName.trim())
    await loadPrincipals()
  } catch (err) {
    humanError.value = errorText(err, 'Could not create principal')
    toastError(humanError.value, errorDetail(err))
  } finally {
    humanPending.value = false
  }
}

/* ----------------------------- Token scopes ----------------------------- */

type ScopeDraft = { type: 'workspace' | 'project'; id: string; access: 'read' | 'write' }

function newScopeDraft(): ScopeDraft {
  return { type: 'project', id: '', access: 'read' }
}

function scopeLabel(scope: TokenScope): string {
  const kind = scope.type === 'workspace' ? 'Workspace' : 'Project'
  const entry =
    scope.type === 'workspace'
      ? scopeWorkspaces.value.find((w) => w.id === scope.id)
      : scopeProjects.value.find((p) => p.id === scope.id)
  const name = `: ${entry ? entry.name : scope.id}`
  return `${kind}${name} · ${scope.access}`
}

type ScopeOption = { id: string; name: string }

function scopeDraftOptions(type: 'workspace' | 'project', currentId = ''): ScopeOption[] {
  const entries: ScopeOption[] = (type === 'workspace' ? scopeWorkspaces.value : scopeProjects.value).map((entry) => ({
    id: entry.id,
    name: entry.name,
  }))
  if (currentId && !entries.some((entry) => entry.id === currentId)) {
    entries.push({ id: currentId, name: `Unlisted (${shortHash(currentId, 8, 4)})` })
  }
  return entries
}

function validateScopeDrafts(drafts: ScopeDraft[], message: string): string {
  for (const draft of drafts) {
    if (!draft.id) return message
  }
  return ''
}

/* ----------------------------- Issue token ----------------------------- */

const issueOpen = ref(false)
const issuePending = ref(false)
const issueError = ref('')
const issuePrincipalId = ref('')
const issueLabel = ref('')
const issueExpires = ref('')
const issueScopes = ref<ScopeDraft[]>([])
const issueLabelRef = ref<HTMLInputElement | null>(null)

const revealOpen = ref(false)
const issued = ref<IssuedToken | null>(null)
const copied = ref(false)
let copyTimer: number | undefined

function openIssue(principal?: Principal) {
  issuePrincipalId.value = principal?.id ?? principals.value[0]?.id ?? ''
  issueLabel.value = ''
  issueExpires.value = ''
  issueScopes.value = []
  issueError.value = ''
  issuePending.value = false
  issueOpen.value = true
  nextTick(() => issueLabelRef.value?.focus())
}

function closeIssue() {
  if (issuePending.value) return
  issueOpen.value = false
}

async function submitIssue() {
  if (issuePending.value) return
  if (!issuePrincipalId.value) {
    issueError.value = 'Select a principal for this token.'
    return
  }
  if (!issueLabel.value.trim()) {
    issueError.value = 'Token label is required.'
    issueLabelRef.value?.focus()
    return
  }
  const scopeError = validateScopeDrafts(issueScopes.value, 'Select a workspace or project for every scope row.')
  if (scopeError) {
    issueError.value = scopeError
    return
  }
  issuePending.value = true
  issueError.value = ''
  const body: Record<string, unknown> = { label: issueLabel.value.trim() }
  if (issueScopes.value.length > 0) {
    body['scopes'] = issueScopes.value.map((scope) => ({ ...scope }))
  }
  const expiresAt = datetimeLocalToRFC3339(issueExpires.value)
  if (expiresAt) body['expires_at'] = expiresAt
  try {
    const res = await apiPost<IssuedToken>(`/v1/principals/${enc(issuePrincipalId.value)}/tokens`, body)
    issueOpen.value = false
    issued.value = res
    copied.value = false
    revealOpen.value = true
    void loadTokens()
    await loadPrincipals()
  } catch (err) {
    issueError.value = errorText(err, 'Could not issue token')
    toastError(issueError.value, errorDetail(err))
  } finally {
    issuePending.value = false
  }
}

async function copyIssued() {
  const plain = issued.value?.plain
  if (!plain) return
  const ok = await copyToClipboard(plain)
  if (ok) {
    copied.value = true
    toastSuccess('Token copied to clipboard')
    if (copyTimer) window.clearTimeout(copyTimer)
    copyTimer = window.setTimeout(() => {
      copied.value = false
    }, 2200)
  } else {
    toastError('Could not copy automatically', 'Select the token text and copy it manually.')
  }
}

function closeReveal() {
  revealOpen.value = false
  issued.value = null
  copied.value = false
}

/* ----------------------------- Revoke token ----------------------------- */

const revokeTarget = ref<TokenMetadata | null>(null)
const revokePending = ref(false)
const revokeError = ref('')

function askRevoke(token: TokenMetadata) {
  revokeTarget.value = token
  revokeError.value = ''
  revokePending.value = false
}

function closeRevoke() {
  if (revokePending.value) return
  revokeTarget.value = null
}

async function confirmRevoke() {
  const target = revokeTarget.value
  if (!target || revokePending.value) return
  revokePending.value = true
  revokeError.value = ''
  try {
    await apiDelete(`/v1/tokens/${enc(target.id)}`)
    revokeTarget.value = null
    toastSuccess('Token revoked', target.label || shortHash(target.token_hint, 10, 4))
    await loadTokens()
  } catch (err) {
    revokeError.value = errorText(err, 'Could not revoke token')
    toastError(revokeError.value, errorDetail(err))
  } finally {
    revokePending.value = false
  }
}

const issuedPrincipalName = computed(() => (issued.value ? principalNameById(issued.value.token.principal_id) : ''))

/* ----------------------------- Edit scopes ----------------------------- */

const editScopesOpen = ref(false)
const editScopesPending = ref(false)
const editScopesError = ref('')
const editScopesToken = ref<TokenMetadata | null>(null)
const editScopesDraft = ref<ScopeDraft[]>([])

function openEditScopes(token: TokenMetadata) {
  editScopesToken.value = token
  editScopesDraft.value = (token.scopes ?? []).map((scope) => ({ ...scope }))
  editScopesError.value = ''
  editScopesPending.value = false
  editScopesOpen.value = true
}

function closeEditScopes() {
  if (editScopesPending.value) return
  editScopesOpen.value = false
  editScopesToken.value = null
}

async function submitEditScopes() {
  const token = editScopesToken.value
  if (!token || editScopesPending.value) return
  const scopeError = validateScopeDrafts(editScopesDraft.value, 'Select a workspace or project for every scope row.')
  if (scopeError) {
    editScopesError.value = scopeError
    return
  }
  editScopesPending.value = true
  editScopesError.value = ''
  try {
    await apiPut(`/v1/tokens/${enc(token.id)}/scopes`, {
      scopes: editScopesDraft.value.map((scope) => ({ ...scope })),
    })
    editScopesOpen.value = false
    editScopesToken.value = null
    toastSuccess('Token scopes updated', token.label || shortHash(token.token_hint, 10, 4))
    await loadTokens()
  } catch (err) {
    editScopesError.value = errorText(err, 'Could not update token scopes')
    toastError(editScopesError.value, errorDetail(err))
  } finally {
    editScopesPending.value = false
  }
}
</script>

<template>
  <div class="h-full overflow-y-auto">
    <div class="mx-auto max-w-6xl px-5 py-5">
      <!-- Header -->
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 class="flex items-center gap-2 text-xl font-bold tracking-tight text-mist-100">
            <Icon name="agent" :size="20" class="text-brand-400" /> Agents &amp; Principals
          </h1>
          <p class="mt-1 text-[13px] text-mist-400">
            Humans and agents that can act in this organization, plus the API tokens they authenticate with.
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn btn-secondary btn-sm" :disabled="refreshing" title="Refresh principals and tokens" @click="refreshAll">
            <Spinner v-if="refreshing" :size="13" />
            <Icon v-else name="refresh" :size="14" />
            Refresh
          </button>
          <button type="button" class="btn btn-secondary btn-sm" @click="openHuman">
            <Icon name="user" :size="14" /> New Human
          </button>
          <button type="button" class="btn btn-primary btn-sm" @click="openAgent">
            <Icon name="plus" :size="14" /> New Agent
          </button>
        </div>
      </div>

      <!-- Principals -->
      <section class="mt-5">
        <div class="mb-2.5 flex flex-wrap items-center gap-2">
          <h2 class="text-sm font-semibold text-mist-100">Principals</h2>
          <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ agentCount }} agent{{ agentCount === 1 ? '' : 's' }}</span>
          <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ humanCount }} human{{ humanCount === 1 ? '' : 's' }}</span>
          <button
            type="button"
            class="btn btn-ghost btn-sm ml-auto"
            :disabled="principals.length === 0"
            title="Issue an API token for a principal"
            @click="openIssue()"
          >
            <Icon name="key" :size="13" /> Issue token
          </button>
        </div>

        <ErrorBanner v-if="principalsError" :message="principalsError" show-retry tone="warning" @retry="loadPrincipals" />

        <div v-if="principals.length === 0 && !principalsError" class="mt-3">
          <EmptyState icon="agent" title="No principals found" description="Create an agent or human principal to assign work and issue API tokens.">
            <button type="button" class="btn btn-primary btn-sm" @click="openAgent">
              <Icon name="plus" :size="14" /> New Agent
            </button>
          </EmptyState>
        </div>

        <div v-else class="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          <article v-for="p in principals" :key="p.id" class="card flex flex-col p-4">
            <div class="flex items-start gap-3">
              <Avatar :name="p.display_name" :seed="p.id" :size="40" />
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <h3 class="truncate text-sm font-semibold text-mist-100" :title="p.display_name">{{ p.display_name }}</h3>
                </div>
                <div class="mt-1 flex flex-wrap items-center gap-1.5">
                  <span
                    class="chip ring-1"
                    :class="
                      p.kind === 'agent'
                        ? 'bg-brand-500/15 text-brand-400 ring-brand-500/30'
                        : 'bg-sky-500/15 text-sky-300 ring-sky-500/30'
                    "
                  >
                    <Icon :name="p.kind === 'agent' ? 'agent' : 'user'" :size="11" />
                    {{ p.kind === 'agent' ? 'Agent' : 'Human' }}
                  </span>
                  <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600" title="Role">{{ p.role || 'member' }}</span>
                  <span
                    class="chip ring-1"
                    :class="
                      p.status === 'active'
                        ? 'bg-emerald-500/15 text-emerald-300 ring-emerald-500/30'
                        : 'bg-ink-700/70 text-mist-400 ring-ink-600'
                    "
                  >{{ p.status || 'unknown' }}</span>
                </div>
              </div>
            </div>

            <!-- Agent metadata -->
            <div v-if="p.kind === 'agent'" class="mt-3 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-xs">
              <template v-if="profileForPrincipal(p)">
                <dl class="grid grid-cols-2 gap-x-3 gap-y-2">
                  <div class="min-w-0">
                    <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Provider</dt>
                    <dd class="truncate text-mist-200">{{ profileLabel('provider', profileForPrincipal(p)) }}</dd>
                  </div>
                  <div class="min-w-0">
                    <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Model</dt>
                    <dd class="truncate font-mono text-[11px] text-mist-200" :title="profileLabel('model', profileForPrincipal(p))">
                      {{ profileLabel('model', profileForPrincipal(p)) }}
                    </dd>
                  </div>
                  <div class="min-w-0">
                    <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Execution mode</dt>
                    <dd>
                      <span class="chip ring-1" :class="modeClass(profileForPrincipal(p)?.execution_mode)">
                        {{ profileForPrincipal(p)?.execution_mode || 'unknown' }}
                      </span>
                    </dd>
                  </div>
                  <div class="min-w-0">
                    <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Reasoning effort</dt>
                    <dd class="truncate text-mist-200">{{ profileLabel('reasoning_effort', profileForPrincipal(p)) }}</dd>
                  </div>
                </dl>
              </template>
              <p v-else class="text-[11px] leading-relaxed text-mist-400">
                Profile details aren't available for this agent yet. Provider, model and execution mode are shown once the agent is created from this panel.
              </p>
            </div>

            <!-- Human metadata -->
            <div v-else class="mt-3 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-xs">
              <p class="flex items-center gap-1.5 text-mist-300">
                <Icon name="mail" :size="13" class="shrink-0 text-mist-400" />
                <span class="truncate">{{ p.email || 'No email on file' }}</span>
              </p>
              <p class="mt-1.5 text-[11px] text-mist-400">Joined {{ formatDate(p.created_at, { withYear: true }) }}</p>
            </div>

            <div class="mt-3 flex items-center justify-between gap-2 border-t border-ink-700/70 pt-3">
              <span class="truncate font-mono text-[10px] text-mist-400" :title="p.id">{{ shortHash(p.id, 10, 4) }}</span>
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :title="`Issue an API token for ${p.display_name}`"
                @click="openIssue(p)"
              >
                <Icon name="key" :size="13" /> Issue Token
              </button>
            </div>
          </article>
        </div>
      </section>

      <!-- Tokens -->
      <section class="mt-8">
        <div class="mb-2.5 flex flex-wrap items-center gap-2">
          <h2 class="flex items-center gap-1.5 text-sm font-semibold text-mist-100">
            <Icon name="key" :size="15" class="text-brand-400" /> API Tokens
          </h2>
          <span class="chip bg-ink-700/70 text-mist-300 ring-1 ring-ink-600">{{ tokens.length }}</span>
          <span class="hidden text-[11px] text-mist-400 sm:inline">Plaintext tokens are shown once at issue time and never stored.</span>
          <div class="ml-auto flex items-center gap-2">
            <button type="button" class="btn btn-ghost btn-sm" :disabled="tokensLoading" title="Reload tokens" @click="loadTokens">
              <Spinner v-if="tokensLoading" :size="13" />
              <Icon v-else name="refresh" :size="14" />
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :disabled="principals.length === 0"
              :title="principals.length ? 'Issue a new API token' : 'Create a principal first'"
              @click="openIssue()"
            >
              <Icon name="plus" :size="14" /> Issue Token
            </button>
          </div>
        </div>

        <ErrorBanner v-if="tokensError" :message="tokensError" show-retry tone="warning" @retry="loadTokens" />
        <ErrorBanner v-if="scopeDirectoryError" :message="`Scope directory: ${scopeDirectoryError}`" show-retry tone="warning" @retry="loadScopeDirectory" />

        <div v-if="tokensLoading && tokens.length === 0" class="space-y-2" aria-busy="true">
          <div v-for="n in 3" :key="n" class="skeleton h-12 rounded-xl"></div>
        </div>

        <EmptyState
          v-else-if="!tokensError && tokens.length === 0"
          icon="key"
          title="No API tokens yet"
          description="Issue a token for a human or agent principal. The plaintext value is displayed once, right after issuing."
        >
          <button type="button" class="btn btn-primary btn-sm" :disabled="principals.length === 0" @click="openIssue()">
            <Icon name="plus" :size="14" /> Issue Token
          </button>
        </EmptyState>

        <div v-else-if="tokens.length > 0" class="card overflow-x-auto">
          <table class="w-full min-w-[820px] text-left text-[13px]">
            <thead>
              <tr class="border-b border-ink-700 text-[11px] tracking-wider text-mist-400 uppercase">
                <th class="px-4 py-2.5 font-semibold">Token</th>
                <th class="px-4 py-2.5 font-semibold">Principal</th>
                <th class="px-4 py-2.5 font-semibold">Access</th>
                <th class="px-4 py-2.5 font-semibold">Status</th>
                <th class="px-4 py-2.5 font-semibold">Expires</th>
                <th class="px-4 py-2.5 font-semibold">Created</th>
                <th class="px-4 py-2.5 font-semibold">Last used</th>
                <th class="px-4 py-2.5 text-right font-semibold">Actions</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="t in tokens" :key="t.id" class="border-b border-ink-700/50 last:border-b-0 hover:bg-ink-750/40">
                <td class="px-4 py-2.5">
                  <div class="font-medium text-mist-100">{{ t.label || 'Untitled token' }}</div>
                  <code class="font-mono text-[11px] text-mist-400" :title="`Token hint: ${t.token_hint}`">{{ t.token_hint || shortHash(t.id, 8, 4) }}</code>
                </td>
                <td class="px-4 py-2.5">
                  <div class="flex items-center gap-2">
                    <Avatar :name="principalNameById(t.principal_id)" :seed="t.principal_id" :size="22" />
                    <span class="truncate text-mist-200">{{ principalNameById(t.principal_id) }}</span>
                  </div>
                </td>
                <td class="px-4 py-2.5">
                  <div v-if="t.scopes && t.scopes.length" class="flex flex-wrap gap-1">
                    <span v-for="scope in t.scopes" :key="`${scope.type}:${scope.id}`" class="chip bg-ink-700/70 text-mist-200 ring-1 ring-ink-600">
                      {{ scopeLabel(scope) }}
                    </span>
                  </div>
                  <span v-else class="chip bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30">Organization (full)</span>
                </td>
                <td class="px-4 py-2.5">
                  <span class="chip" :class="tokenStatus(t).cls">{{ tokenStatus(t).label }}</span>
                </td>
                <td class="px-4 py-2.5 text-xs text-mist-300" :title="t.expires_at ? formatDateTime(t.expires_at) : 'No expiry'">
                  {{ t.expires_at ? formatDate(t.expires_at, { withYear: true }) : 'Never' }}
                </td>
                <td class="px-4 py-2.5 text-xs text-mist-300" :title="formatDateTime(t.created_at)">
                  {{ formatDate(t.created_at, { withYear: true }) }}
                </td>
                <td class="px-4 py-2.5 text-xs text-mist-300" :title="t.last_used_at ? formatDateTime(t.last_used_at) : 'Never used'">
                  {{ t.last_used_at ? relativeTime(t.last_used_at) : 'Never' }}
                </td>
                <td class="px-4 py-2.5 text-right">
                  <div class="inline-flex items-center gap-1.5">
                    <button
                      type="button"
                      class="btn btn-secondary btn-sm"
                      :disabled="t.status === 'revoked'"
                      :title="t.status === 'revoked' ? 'Token is revoked' : 'Edit token scopes'"
                      @click="openEditScopes(t)"
                    >
                      <Icon name="key" :size="13" /> Scopes
                    </button>
                    <button
                      type="button"
                      class="btn btn-danger btn-sm"
                      :disabled="t.status === 'revoked'"
                      :title="t.status === 'revoked' ? 'Token already revoked' : 'Revoke this token'"
                      @click="askRevoke(t)"
                    >
                      <Icon name="trash" :size="13" /> Revoke
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </div>

    <!-- Create Agent modal -->
    <Modal :open="agentOpen" title="New agent" subtitle="Create an agent principal with declared model metadata." max-width="max-w-lg" :closeable="!agentPending" @close="closeAgent">
      <form id="create-agent-form" class="space-y-3.5" @submit.prevent="submitAgent">
        <div>
          <label for="agent-name" class="label">Display name</label>
          <input id="agent-name" ref="agentNameRef" v-model="agentForm.displayName" type="text" class="input" placeholder="e.g. Builder Bot" maxlength="120" autocomplete="off" :disabled="agentPending" />
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="agent-provider" class="label">Provider</label>
            <input id="agent-provider" v-model="agentForm.provider" type="text" class="input" placeholder="anthropic, openai, local…" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-model" class="label">Model</label>
            <input id="agent-model" v-model="agentForm.model" type="text" class="input font-mono text-xs" placeholder="model name" autocomplete="off" spellcheck="false" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-exec-mode" class="label">Execution mode</label>
            <select id="agent-exec-mode" v-model="agentForm.executionMode" class="input" :disabled="agentPending">
              <option value="interactive">interactive</option>
              <option value="auto">auto</option>
              <option value="turbo">turbo</option>
            </select>
          </div>
          <div>
            <label for="agent-reasoning" class="label">Reasoning effort <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-reasoning" v-model="agentForm.reasoningEffort" type="text" class="input" placeholder="low, medium, high…" list="reasoning-effort-options" autocomplete="off" :disabled="agentPending" />
            <datalist id="reasoning-effort-options">
              <option value="low"></option>
              <option value="medium"></option>
              <option value="high"></option>
            </datalist>
          </div>
          <div>
            <label for="agent-model-version" class="label">Model version <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-model-version" v-model="agentForm.modelVersion" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-reasoning-mode" class="label">Reasoning mode <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-reasoning-mode" v-model="agentForm.reasoningMode" type="text" class="input" maxlength="128" placeholder="e.g. extended, standard" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-temperature" class="label">Temperature <span class="normal-case opacity-60">(0–2, optional)</span></label>
            <input id="agent-temperature" v-model="agentForm.temperature" type="number" min="0" max="2" step="0.1" class="input" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-top-p" class="label">Top P <span class="normal-case opacity-60">((0,1], optional)</span></label>
            <input id="agent-top-p" v-model="agentForm.topP" type="number" min="0.01" max="1" step="0.05" class="input" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-harness" class="label">Harness <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-harness" v-model="agentForm.harness" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-harness-version" class="label">Harness version <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-harness-version" v-model="agentForm.harnessVersion" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-client-version" class="label">Client version <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-client-version" v-model="agentForm.clientVersion" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-prompt-template" class="label">Prompt template ID <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-prompt-template" v-model="agentForm.promptTemplateId" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-session-id" class="label">Session ID <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-session-id" v-model="agentForm.sessionId" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
          <div>
            <label for="agent-run-id" class="label">Run ID <span class="normal-case opacity-60">(optional)</span></label>
            <input id="agent-run-id" v-model="agentForm.runId" type="text" class="input" maxlength="128" autocomplete="off" :disabled="agentPending" />
          </div>
        </div>
        <div>
          <label for="agent-metadata" class="label">Metadata <span class="normal-case opacity-60">(optional JSON object of string values)</span></label>
          <input id="agent-metadata" v-model="agentForm.metadata" type="text" class="input font-mono text-xs" placeholder='{"team":"platform"}' autocomplete="off" spellcheck="false" :disabled="agentPending" />
        </div>
        <div>
          <label for="agent-role" class="label">Role <span class="normal-case opacity-60">(optional — defaults to “agent”)</span></label>
          <input id="agent-role" v-model="agentForm.role" type="text" class="input" placeholder="agent" maxlength="60" autocomplete="off" :disabled="agentPending" />
        </div>
        <p class="text-[11px] leading-relaxed text-mist-400">
          Execution modes <span class="text-mist-300">auto</span> and <span class="text-mist-300">turbo</span> are autonomous. Interactive agents ask for confirmation on destructive actions.
        </p>
        <p v-if="agentError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">{{ agentError }}</p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="agentPending" @click="closeAgent">Cancel</button>
        <button type="submit" form="create-agent-form" class="btn btn-primary" :disabled="agentPending">
          <Spinner v-if="agentPending" :size="14" />
          {{ agentPending ? 'Creating…' : 'Create agent' }}
        </button>
      </template>
    </Modal>

    <!-- Create Human modal -->
    <Modal :open="humanOpen" title="New human principal" subtitle="Add a teammate who can own tasks and review decisions." max-width="max-w-md" :closeable="!humanPending" @close="closeHuman">
      <form id="create-human-form" class="space-y-3.5" @submit.prevent="submitHuman">
        <div>
          <label for="human-name" class="label">Display name</label>
          <input id="human-name" ref="humanNameRef" v-model="humanForm.displayName" type="text" class="input" placeholder="e.g. Alex Rivera" maxlength="120" autocomplete="off" :disabled="humanPending" />
        </div>
        <div>
          <label for="human-email" class="label">Email <span class="normal-case opacity-60">(optional)</span></label>
          <input id="human-email" v-model="humanForm.email" type="email" class="input" placeholder="alex@example.com" autocomplete="off" :disabled="humanPending" />
        </div>
        <div>
          <label for="human-role" class="label">Role <span class="normal-case opacity-60">(optional — defaults to “member”)</span></label>
          <input id="human-role" v-model="humanForm.role" type="text" class="input" placeholder="member" maxlength="60" autocomplete="off" :disabled="humanPending" />
        </div>
        <p v-if="humanError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">{{ humanError }}</p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="humanPending" @click="closeHuman">Cancel</button>
        <button type="submit" form="create-human-form" class="btn btn-primary" :disabled="humanPending">
          <Spinner v-if="humanPending" :size="14" />
          {{ humanPending ? 'Creating…' : 'Create human' }}
        </button>
      </template>
    </Modal>

    <!-- Issue Token modal -->
    <Modal :open="issueOpen" title="Issue API token" subtitle="The plaintext token is shown once, right after issuing." max-width="max-w-md" :closeable="!issuePending" @close="closeIssue">
      <form id="issue-token-form" class="space-y-3.5" @submit.prevent="submitIssue">
        <div>
          <label for="issue-principal" class="label">Principal</label>
          <select id="issue-principal" v-model="issuePrincipalId" class="input" :disabled="issuePending">
            <option value="" disabled>Select a principal…</option>
            <option v-for="p in principals" :key="p.id" :value="p.id">
              {{ p.display_name }}{{ p.kind === 'agent' ? ' (agent)' : ' (human)' }}
            </option>
          </select>
        </div>
        <div>
          <label for="issue-label" class="label">Label</label>
          <input id="issue-label" ref="issueLabelRef" v-model="issueLabel" type="text" class="input" placeholder="e.g. local-dev-laptop" maxlength="120" autocomplete="off" :disabled="issuePending" />
        </div>
        <div>
          <label for="issue-expires" class="label">Expires <span class="normal-case opacity-60">(optional — never expires when blank)</span></label>
          <input id="issue-expires" v-model="issueExpires" type="datetime-local" class="input" :disabled="issuePending" />
        </div>
        <div class="rounded-lg border border-ink-700 bg-ink-900/40 p-3">
          <div class="flex items-center justify-between gap-2">
            <div>
              <p class="label mb-0">Access scopes</p>
              <p class="mt-1 text-[11px] text-mist-400">No scopes means organization-wide access. Add workspace or project grants to restrict the token.</p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm shrink-0" :disabled="issuePending" @click="issueScopes.push(newScopeDraft())">
              <Icon name="plus" :size="12" /> Add scope
            </button>
          </div>
          <p v-if="scopeDirectoryLoading" class="mt-2 text-[11px] text-mist-400">Loading workspaces and projects…</p>
          <p v-else-if="scopeDirectoryError" class="mt-2 text-[11px] text-amber-300" role="status">{{ scopeDirectoryError }}</p>
          <div v-if="issueScopes.length" class="mt-3 space-y-2">
            <div v-for="(scope, idx) in issueScopes" :key="idx" class="grid grid-cols-[1fr_1fr_1fr_auto] gap-2">
              <select v-model="scope.type" class="input text-xs" :disabled="issuePending" @change="scope.id = ''">
                <option value="workspace">Workspace</option>
                <option value="project">Project</option>
              </select>
              <select v-model="scope.id" class="input text-xs" :disabled="issuePending">
                <option value="" disabled>Select…</option>
                <option v-for="entry in scopeDraftOptions(scope.type, scope.id)" :key="entry.id" :value="entry.id">{{ entry.name }}</option>
              </select>
              <select v-model="scope.access" class="input text-xs" :disabled="issuePending">
                <option value="read">Read</option>
                <option value="write">Write</option>
              </select>
              <button type="button" class="btn btn-ghost btn-sm px-2" :disabled="issuePending" title="Remove scope" @click="issueScopes.splice(idx, 1)">
                <Icon name="trash" :size="13" />
              </button>
            </div>
          </div>
        </div>
        <p v-if="issueError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">{{ issueError }}</p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="issuePending" @click="closeIssue">Cancel</button>
        <button type="submit" form="issue-token-form" class="btn btn-primary" :disabled="issuePending || !issuePrincipalId">
          <Spinner v-if="issuePending" :size="14" />
          <Icon v-else name="key" :size="14" />
          {{ issuePending ? 'Issuing…' : 'Issue token' }}
        </button>
      </template>
    </Modal>

    <!-- Token reveal modal -->
    <Modal :open="revealOpen" title="Token issued" :subtitle="issued ? `${issued.token.label || 'API token'} · ${issuedPrincipalName}` : ''" max-width="max-w-lg" @close="closeReveal">
      <div v-if="issued" class="space-y-3.5">
        <div class="flex items-start gap-2.5 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2.5 text-xs text-amber-200" role="alert">
          <Icon name="alertTriangle" :size="16" class="mt-0.5 shrink-0" />
          <p class="leading-relaxed">
            <span class="font-semibold">Copy this token now.</span> It is shown only once and cannot be retrieved again. Store it in a secure secret manager.
          </p>
        </div>
        <div>
          <label class="label" for="issued-token-value">Plaintext token</label>
          <div class="flex items-stretch gap-2">
            <code
              id="issued-token-value"
              class="min-w-0 flex-1 overflow-x-auto whitespace-nowrap rounded-lg border border-ink-600 bg-ink-950 px-3 py-2.5 font-mono text-[12.5px] text-emerald-300 select-all"
            >{{ issued.plain }}</code>
            <button type="button" class="btn btn-primary shrink-0 self-stretch" @click="copyIssued">
              <Icon :name="copied ? 'check' : 'copy'" :size="15" />
              {{ copied ? 'Copied' : 'Copy' }}
            </button>
          </div>
        </div>
        <dl class="grid grid-cols-2 gap-x-4 gap-y-2 rounded-lg border border-ink-700 bg-ink-900/50 px-3 py-2.5 text-xs">
          <div>
            <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Token hint</dt>
            <dd class="font-mono text-mist-200">{{ issued.token.token_hint }}</dd>
          </div>
          <div>
            <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Expires</dt>
            <dd class="text-mist-200">{{ issued.token.expires_at ? formatDateTime(issued.token.expires_at) : 'Never' }}</dd>
          </div>
          <div>
            <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Principal</dt>
            <dd class="truncate text-mist-200">{{ issuedPrincipalName }}</dd>
          </div>
          <div>
            <dt class="text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Token ID</dt>
            <dd class="font-mono text-[11px] break-all text-mist-200">{{ issued.token.id }}</dd>
          </div>
        </dl>
      </div>
      <template #footer>
        <button type="button" class="btn btn-primary" @click="closeReveal">
          <Icon name="check" :size="14" /> I've copied the token
        </button>
      </template>
    </Modal>

    <!-- Revoke confirm modal -->
    <!-- Edit scopes modal -->
    <Modal :open="editScopesOpen" title="Edit token scopes" :subtitle="editScopesToken ? `${editScopesToken.label || 'API token'} · ${principalNameById(editScopesToken.principal_id)}` : ''" max-width="max-w-lg" :closeable="!editScopesPending" @close="closeEditScopes">
      <form id="edit-scopes-form" class="space-y-3.5" @submit.prevent="submitEditScopes">
        <p class="text-[11px] leading-relaxed text-mist-400">
          Update the scopes without rotating the token. Removing every scope makes the token organization-wide; keep at least one scope for least privilege.
        </p>
        <div class="flex items-center justify-between gap-2">
          <p class="text-xs font-medium text-mist-200">Scopes</p>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="editScopesPending" @click="editScopesDraft.push(newScopeDraft())">
            <Icon name="plus" :size="12" /> Add scope
          </button>
        </div>
        <p v-if="scopeDirectoryLoading" class="text-[11px] text-mist-400">Loading workspaces and projects…</p>
        <p v-else-if="scopeDirectoryError" class="text-[11px] text-amber-300" role="status">{{ scopeDirectoryError }}</p>
        <div v-if="editScopesDraft.length" class="space-y-2">
          <div v-for="(scope, idx) in editScopesDraft" :key="idx" class="grid grid-cols-[1fr_1fr_1fr_auto] gap-2">
            <select v-model="scope.type" class="input text-xs" :disabled="editScopesPending" @change="scope.id = ''">
              <option value="workspace">Workspace</option>
              <option value="project">Project</option>
            </select>
            <select v-model="scope.id" class="input text-xs" :disabled="editScopesPending">
              <option value="" disabled>Select…</option>
              <option v-for="entry in scopeDraftOptions(scope.type, scope.id)" :key="entry.id" :value="entry.id">{{ entry.name }}</option>
            </select>
            <select v-model="scope.access" class="input text-xs" :disabled="editScopesPending">
              <option value="read">Read</option>
              <option value="write">Write</option>
            </select>
            <button type="button" class="btn btn-ghost btn-sm px-2" :disabled="editScopesPending" title="Remove scope" @click="editScopesDraft.splice(idx, 1)">
              <Icon name="trash" :size="13" />
            </button>
          </div>
        </div>
        <p v-else class="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">This token has no scopes and currently grants organization-wide access.</p>
        <p v-if="editScopesError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">{{ editScopesError }}</p>
      </form>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="editScopesPending" @click="closeEditScopes">Cancel</button>
        <button type="submit" form="edit-scopes-form" class="btn btn-primary" :disabled="editScopesPending">
          <Spinner v-if="editScopesPending" :size="14" />
          {{ editScopesPending ? 'Saving…' : 'Save scopes' }}
        </button>
      </template>
    </Modal>

    <Modal :open="!!revokeTarget" title="Revoke token" max-width="max-w-md" :closeable="!revokePending" @close="closeRevoke">
      <div v-if="revokeTarget" class="space-y-3">
        <p class="text-[13px] leading-relaxed text-mist-200">
          Revoke <span class="font-semibold text-mist-100">{{ revokeTarget.label || 'this token' }}</span>
          (<code class="font-mono text-[11px] text-mist-300">{{ revokeTarget.token_hint || shortHash(revokeTarget.id) }}</code>)
          for <span class="font-semibold text-mist-100">{{ principalNameById(revokeTarget.principal_id) }}</span>?
        </p>
        <p class="text-xs text-mist-400">Requests using this token will start failing immediately. This cannot be undone.</p>
        <p v-if="revokeError" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">{{ revokeError }}</p>
      </div>
      <template #footer>
        <button type="button" class="btn btn-ghost" :disabled="revokePending" @click="closeRevoke">Cancel</button>
        <button type="button" class="btn btn-danger" :disabled="revokePending" @click="confirmRevoke">
          <Spinner v-if="revokePending" :size="14" />
          <Icon v-else name="trash" :size="14" />
          {{ revokePending ? 'Revoking…' : 'Revoke token' }}
        </button>
      </template>
    </Modal>
  </div>
</template>
