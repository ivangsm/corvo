<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import EmptyState from '../components/EmptyState.vue'
import ErrorBanner from '../components/ErrorBanner.vue'
import Icon from '../components/Icon.vue'
import ProjectSelect from '../components/ProjectSelect.vue'
import Spinner from '../components/Spinner.vue'
import { apiGet, apiPost, errorDetail, errorText } from '../lib/api'
import { formatDateTime, prettyJson, relativeTime, shortHash, shortId } from '../lib/format'
import { activeProjectId, principalName } from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import type { AuditEvent, OutboxEvent } from '../lib/types'

const enc = encodeURIComponent
const PAGE_LIMIT = 50

type TabKey = 'audit' | 'outbox'
const tab = ref<TabKey>('audit')
const refreshing = ref(false)

/* --------------------------------- Audit --------------------------------- */

const events = ref<AuditEvent[]>([])
const auditLoading = ref(false)
const auditLoadingMore = ref(false)
const auditError = ref('')
const auditLoaded = ref(false)
const auditNextSeq = ref(0)
const auditHasMore = ref(false)

async function loadAudit(reset: boolean) {
  const pid = activeProjectId.value
  if (!pid) return
  if (reset) {
    auditLoading.value = true
    auditError.value = ''
    events.value = []
    auditNextSeq.value = 0
    auditHasMore.value = false
  } else {
    if (auditLoadingMore.value) return
    auditLoadingMore.value = true
  }
  try {
    const query: Record<string, string | number> = { limit: PAGE_LIMIT }
    if (!reset && auditNextSeq.value > 0) query['after_seq'] = auditNextSeq.value
    const res = await apiGet<{ events?: AuditEvent[]; next_after_seq?: number }>(
      `/v1/projects/${enc(pid)}/audit`,
      query,
    )
    if (pid !== activeProjectId.value) return
    const batch = Array.isArray(res?.events) ? res.events : []
    if (reset) {
      events.value = batch
    } else {
      const seen = new Set(events.value.map((e) => e.id))
      const merged = [...events.value]
      for (const e of batch) {
        if (!seen.has(e.id)) {
          seen.add(e.id)
          merged.push(e)
        }
      }
      events.value = merged
    }
    auditNextSeq.value = typeof res?.next_after_seq === 'number' ? res.next_after_seq : auditNextSeq.value
    auditHasMore.value = reset ? batch.length >= PAGE_LIMIT : batch.length > 0
    auditLoaded.value = true
  } catch (err) {
    if (pid !== activeProjectId.value) return
    if (reset) {
      auditError.value = errorText(err, 'Could not load audit events')
    } else {
      toastError(errorText(err, 'Could not load more audit events'), errorDetail(err))
    }
  } finally {
    if (pid === activeProjectId.value) {
      auditLoading.value = false
      auditLoadingMore.value = false
    }
  }
}

const verifyResult = ref<{ verified: boolean; chainId?: string; error?: string; reason?: string } | null>(null)
const verifying = ref(false)

async function verifyChain() {
  const pid = activeProjectId.value
  if (!pid || verifying.value) return
  verifying.value = true
  verifyResult.value = null
  try {
    const res = await apiPost<{ verified: boolean; chain_id: string }>(`/v1/projects/${enc(pid)}/audit/verify`, {})
    if (pid !== activeProjectId.value) return
    verifyResult.value = { verified: !!res?.verified, chainId: res?.chain_id }
    if (res?.verified) toastSuccess('Audit chain verified', res.chain_id)
    else toastError('Audit chain verification did not confirm integrity')
  } catch (err) {
    if (pid !== activeProjectId.value) return
    const reason =
      err && typeof err === 'object' && 'details' in err
        ? (err as { details?: Record<string, unknown> }).details?.['reason']
        : undefined
    const message = errorText(err, 'Audit chain verification failed')
    verifyResult.value = {
      verified: false,
      error: message,
      reason: typeof reason === 'string' && reason !== message ? reason : undefined,
    }
    toastError(message, typeof reason === 'string' ? reason : errorDetail(err))
  } finally {
    verifying.value = false
  }
}

function outcomeClass(outcome: string): string {
  const o = (outcome ?? '').toLowerCase()
  if (o.includes('fail') || o.includes('deny') || o.includes('error') || o.includes('reject') || o.includes('conflict'))
    return 'bg-red-500/15 text-red-300 ring-1 ring-red-500/30'
  if (o.includes('pending') || o.includes('await') || o.includes('block'))
    return 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
  if (o.includes('success') || o.includes('ok') || o.includes('allow') || o.includes('record') || o.includes('complete'))
    return 'bg-emerald-500/15 text-emerald-300 ring-1 ring-emerald-500/30'
  return 'bg-ink-700/70 text-mist-300 ring-1 ring-ink-600'
}

/* --------------------------------- Outbox -------------------------------- */

const outbox = ref<OutboxEvent[]>([])
const outboxLoading = ref(false)
const outboxLoadingMore = ref(false)
const outboxError = ref('')
const outboxLoaded = ref(false)
const outboxNextSeq = ref(0)
const outboxHasMore = ref(false)

async function loadOutbox(reset: boolean) {
  const pid = activeProjectId.value
  if (!pid) return
  if (reset) {
    outboxLoading.value = true
    outboxError.value = ''
    outbox.value = []
    outboxNextSeq.value = 0
    outboxHasMore.value = false
  } else {
    if (outboxLoadingMore.value) return
    outboxLoadingMore.value = true
  }
  try {
    const query: Record<string, string | number> = { project_id: pid, limit: PAGE_LIMIT }
    if (!reset && outboxNextSeq.value > 0) query['after_sequence'] = outboxNextSeq.value
    const res = await apiGet<{ events?: OutboxEvent[]; next_after_sequence?: number }>('/v1/outbox', query)
    if (pid !== activeProjectId.value) return
    const batch = Array.isArray(res?.events) ? res.events : []
    if (reset) {
      outbox.value = batch
    } else {
      const seen = new Set(outbox.value.map((e) => e.id))
      const merged = [...outbox.value]
      for (const e of batch) {
        if (!seen.has(e.id)) {
          seen.add(e.id)
          merged.push(e)
        }
      }
      outbox.value = merged
    }
    outboxNextSeq.value =
      typeof res?.next_after_sequence === 'number' ? res.next_after_sequence : outboxNextSeq.value
    outboxHasMore.value = reset ? batch.length >= PAGE_LIMIT : batch.length > 0
    outboxLoaded.value = true
  } catch (err) {
    if (pid !== activeProjectId.value) return
    if (reset) {
      outboxError.value = errorText(err, 'Could not load outbox events')
    } else {
      toastError(errorText(err, 'Could not load more outbox events'), errorDetail(err))
    }
  } finally {
    if (pid === activeProjectId.value) {
      outboxLoading.value = false
      outboxLoadingMore.value = false
    }
  }
}

/* -------------------------------- Lifecycle ------------------------------- */

function resetAll() {
  events.value = []
  auditError.value = ''
  auditLoaded.value = false
  auditNextSeq.value = 0
  auditHasMore.value = false
  verifyResult.value = null
  outbox.value = []
  outboxError.value = ''
  outboxLoaded.value = false
  outboxNextSeq.value = 0
  outboxHasMore.value = false
}

watch(
  activeProjectId,
  (pid, prev) => {
    if (prev !== undefined) resetAll()
    if (!pid) return
    if (tab.value === 'audit') void loadAudit(true)
    else void loadOutbox(true)
  },
  { immediate: true },
)

watch(tab, (next) => {
  const pid = activeProjectId.value
  if (!pid) return
  if (next === 'audit' && !auditLoaded.value) void loadAudit(true)
  if (next === 'outbox' && !outboxLoaded.value) void loadOutbox(true)
})

async function refresh() {
  const pid = activeProjectId.value
  if (!pid || refreshing.value) return
  refreshing.value = true
  try {
    if (tab.value === 'audit') await loadAudit(true)
    else await loadOutbox(true)
  } finally {
    refreshing.value = false
  }
}

const auditTabCount = computed(() => (auditLoaded.value ? events.value.length : null))
const outboxTabCount = computed(() => (outboxLoaded.value ? outbox.value.length : null))
</script>

<template>
  <div class="flex h-full flex-col">
    <!-- Header -->
    <header class="shrink-0 border-b border-ink-700/70 bg-ink-900/60 px-5 pt-3 pb-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-xs text-mist-400">{{ activeProjectId ? 'Project audit trail' : 'Audit & outbox' }}</p>
          <h1 class="mt-0.5 flex items-center gap-2 text-xl font-bold tracking-tight text-mist-100">
            <Icon name="audit" :size="20" class="text-brand-400" /> Audit &amp; Outbox
          </h1>
          <p class="mt-1 text-[13px] text-mist-400">
            Hash-chained audit events and durable outbox records for this project.
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <ProjectSelect aria-label="Select project for audit" placeholder="Select a project…" />
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="!activeProjectId || refreshing"
            title="Reload current tab"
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
          icon="audit"
          title="Choose a project to inspect its audit trail"
          description="Audit events and outbox records are scoped per project. Select a project above to browse the chain and verify its integrity."
        />
      </div>

      <div v-else class="mx-auto max-w-7xl px-5 py-4">
        <!-- Tabs -->
        <div class="flex flex-wrap items-center gap-2 border-b border-ink-700 pb-2" role="tablist" aria-label="Audit sections">
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'audit'"
            class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
            :class="
              tab === 'audit'
                ? 'bg-brand-500/15 text-mist-100 ring-1 ring-brand-500/35'
                : 'text-mist-400 hover:bg-ink-750 hover:text-mist-200'
            "
            @click="tab = 'audit'"
          >
            <Icon name="shield" :size="14" :class="tab === 'audit' ? 'text-brand-400' : ''" /> Audit events
            <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[10px] font-semibold text-mist-300 tabular-nums">
              {{ auditTabCount === null ? '…' : auditTabCount }}{{ auditHasMore ? '+' : '' }}
            </span>
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'outbox'"
            class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
            :class="
              tab === 'outbox'
                ? 'bg-brand-500/15 text-mist-100 ring-1 ring-brand-500/35'
                : 'text-mist-400 hover:bg-ink-750 hover:text-mist-200'
            "
            @click="tab = 'outbox'"
          >
            <Icon name="send" :size="14" :class="tab === 'outbox' ? 'text-brand-400' : ''" /> Outbox
            <span class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[10px] font-semibold text-mist-300 tabular-nums">
              {{ outboxTabCount === null ? '…' : outboxTabCount }}{{ outboxHasMore ? '+' : '' }}
            </span>
          </button>

          <button
            v-if="tab === 'audit'"
            type="button"
            class="btn btn-primary btn-sm ml-auto"
            :disabled="verifying"
            title="Verify the audit hash chain for this project"
            @click="verifyChain"
          >
            <Spinner v-if="verifying" :size="13" />
            <Icon v-else name="shield" :size="14" />
            {{ verifying ? 'Verifying…' : 'Verify chain' }}
          </button>
        </div>

        <!-- ============================ Audit tab ============================ -->
        <section v-if="tab === 'audit'" class="mt-4" role="tabpanel" aria-label="Audit events">
          <!-- Verification banner -->
          <div
            v-if="verifyResult && verifyResult.verified"
            class="mb-4 flex items-start gap-2.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3.5 py-2.5 text-[13px] text-emerald-200"
            role="status"
          >
            <Icon name="shield" :size="16" class="mt-0.5 shrink-0" />
            <div class="min-w-0 flex-1">
              <p class="font-medium">Audit chain verified — every event links to its predecessor.</p>
              <p v-if="verifyResult.chainId" class="mt-0.5 text-[11px] break-all text-emerald-300/80">
                Chain ID: <code class="font-mono">{{ verifyResult.chainId }}</code>
              </p>
            </div>
          </div>
          <div
            v-else-if="verifyResult && !verifyResult.verified"
            class="mb-4 flex items-start gap-2.5 rounded-lg border border-red-500/40 bg-red-500/10 px-3.5 py-2.5 text-[13px] text-red-200"
            role="alert"
          >
            <Icon name="alertTriangle" :size="16" class="mt-0.5 shrink-0" />
            <div class="min-w-0 flex-1">
              <p class="font-medium">Audit chain verification failed</p>
              <p class="mt-0.5 text-xs break-words">{{ verifyResult.error }}</p>
              <p v-if="verifyResult.reason" class="mt-1 text-[11px] break-words text-red-300/90">
                Reason: <code class="font-mono">{{ verifyResult.reason }}</code>
              </p>
            </div>
          </div>

          <!-- Loading -->
          <div v-if="auditLoading && events.length === 0" class="space-y-2" aria-busy="true">
            <div v-for="n in 6" :key="n" class="skeleton h-12 rounded-lg"></div>
          </div>

          <ErrorBanner v-else-if="auditError" :message="`Could not load audit events: ${auditError}`" show-retry @retry="loadAudit(true)" />

          <EmptyState
            v-else-if="events.length === 0"
            icon="shield"
            title="No audit events yet"
            description="Mutations in this project are recorded here in order with hashes linking each event to the previous one."
          />

          <template v-else>
            <div class="card overflow-x-auto">
              <table class="w-full min-w-[1040px] text-left text-[13px]">
                <thead>
                  <tr class="border-b border-ink-700 text-[11px] tracking-wider text-mist-400 uppercase">
                    <th class="px-3 py-2.5 font-semibold">Seq</th>
                    <th class="px-3 py-2.5 font-semibold">Action</th>
                    <th class="px-3 py-2.5 font-semibold">Actor</th>
                    <th class="px-3 py-2.5 font-semibold">Resource</th>
                    <th class="px-3 py-2.5 font-semibold">Outcome</th>
                    <th class="px-3 py-2.5 font-semibold">Hash</th>
                    <th class="px-3 py-2.5 font-semibold">Timestamp</th>
                    <th class="px-3 py-2.5 font-semibold">Request ID</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="e in events" :key="e.id" class="border-b border-ink-700/50 last:border-b-0 hover:bg-ink-750/40">
                    <td class="px-3 py-2.5 font-mono text-xs text-mist-300 tabular-nums">{{ e.chain_seq }}</td>
                    <td class="px-3 py-2.5">
                      <span class="font-mono text-[12px] font-medium text-mist-100">{{ e.action }}</span>
                      <span v-if="e.trace_id" class="mt-0.5 block font-mono text-[10px] text-mist-400" :title="`Trace ${e.trace_id}`">trace {{ shortId(e.trace_id) }}</span>
                    </td>
                    <td class="px-3 py-2.5">
                      <div class="flex items-center gap-1.5">
                        <span class="max-w-[140px] truncate text-xs text-mist-200" :title="`${e.actor_principal_id} (${e.actor_kind})`">
                          {{ principalName(e.actor_principal_id) }}
                        </span>
                        <span class="chip bg-ink-700/70 text-[10px] text-mist-400 ring-1 ring-ink-600">{{ e.actor_kind || 'actor' }}</span>
                      </div>
                    </td>
                    <td class="px-3 py-2.5">
                      <span class="block text-xs text-mist-200">{{ e.resource_type || '—' }}</span>
                      <code class="block max-w-[120px] truncate font-mono text-[10px] text-mist-400" :title="e.resource_id">{{ shortId(e.resource_id) }}</code>
                    </td>
                    <td class="px-3 py-2.5">
                      <span class="chip" :class="outcomeClass(e.outcome)">{{ e.outcome || 'unknown' }}</span>
                    </td>
                    <td class="px-3 py-2.5">
                      <code class="font-mono text-[11px] text-mist-300" :title="`hash: ${e.hash}\nprevious: ${e.previous_hash}`">{{ shortHash(e.hash, 10, 6) }}</code>
                    </td>
                    <td class="px-3 py-2.5">
                      <span class="block text-xs text-mist-200">{{ formatDateTime(e.created_at) }}</span>
                      <span class="block text-[10px] text-mist-400">{{ relativeTime(e.created_at) }}</span>
                    </td>
                    <td class="px-3 py-2.5">
                      <code class="font-mono text-[11px] text-mist-300" :title="e.request_id || 'No request id'">{{ e.request_id ? shortHash(e.request_id, 8, 4) : '—' }}</code>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div class="mt-3 flex items-center justify-center gap-2">
              <button
                v-if="auditHasMore"
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="auditLoadingMore"
                @click="loadAudit(false)"
              >
                <Spinner v-if="auditLoadingMore" :size="13" />
                <Icon v-else name="chevronDown" :size="14" />
                {{ auditLoadingMore ? 'Loading…' : 'Load more events' }}
              </button>
              <span v-else class="text-[11px] text-mist-400">End of audit log · {{ events.length }} event{{ events.length === 1 ? '' : 's' }} shown</span>
            </div>
          </template>
        </section>

        <!-- ============================ Outbox tab ============================ -->
        <section v-else class="mt-4" role="tabpanel" aria-label="Outbox events">
          <div v-if="outboxLoading && outbox.length === 0" class="space-y-2" aria-busy="true">
            <div v-for="n in 6" :key="n" class="skeleton h-12 rounded-lg"></div>
          </div>

          <ErrorBanner v-else-if="outboxError" :message="`Could not load outbox events: ${outboxError}`" show-retry @retry="loadOutbox(true)" />

          <EmptyState
            v-else-if="outbox.length === 0"
            icon="send"
            title="No outbox events yet"
            description="Durable integration events emitted by this project's mutations will appear here in sequence order."
          />

          <template v-else>
            <div class="card overflow-x-auto">
              <table class="w-full min-w-[820px] text-left text-[13px]">
                <thead>
                  <tr class="border-b border-ink-700 text-[11px] tracking-wider text-mist-400 uppercase">
                    <th class="px-3 py-2.5 font-semibold">Sequence</th>
                    <th class="px-3 py-2.5 font-semibold">Event type</th>
                    <th class="px-3 py-2.5 font-semibold">Entity</th>
                    <th class="px-3 py-2.5 font-semibold">Created at</th>
                    <th class="px-3 py-2.5 font-semibold">Payload</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="e in outbox" :key="e.id" class="border-b border-ink-700/50 align-top last:border-b-0 hover:bg-ink-750/40">
                    <td class="px-3 py-2.5 font-mono text-xs text-mist-300 tabular-nums">{{ e.sequence }}</td>
                    <td class="px-3 py-2.5">
                      <span class="font-mono text-[12px] font-medium break-all text-mist-100">{{ e.event_type }}</span>
                    </td>
                    <td class="px-3 py-2.5">
                      <span class="block text-xs text-mist-200">{{ e.entity_type || '—' }}</span>
                      <code class="block max-w-[160px] truncate font-mono text-[10px] text-mist-400" :title="e.entity_id">{{ shortId(e.entity_id) }}</code>
                    </td>
                    <td class="px-3 py-2.5">
                      <span class="block text-xs text-mist-200">{{ formatDateTime(e.created_at) }}</span>
                      <span class="block text-[10px] text-mist-400">{{ relativeTime(e.created_at) }}</span>
                    </td>
                    <td class="px-3 py-2.5">
                      <details v-if="e.payload_json" class="text-xs">
                        <summary class="cursor-pointer text-[11px] font-medium text-brand-400 select-none hover:underline">View payload</summary>
                        <pre class="mt-2 max-h-[260px] max-w-[420px] overflow-auto rounded-lg border border-ink-700 bg-ink-950/80 p-2.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-words text-mist-200">{{ prettyJson(e.payload_json) }}</pre>
                      </details>
                      <span v-else class="text-xs text-mist-400">—</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div class="mt-3 flex items-center justify-center gap-2">
              <button
                v-if="outboxHasMore"
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="outboxLoadingMore"
                @click="loadOutbox(false)"
              >
                <Spinner v-if="outboxLoadingMore" :size="13" />
                <Icon v-else name="chevronDown" :size="14" />
                {{ outboxLoadingMore ? 'Loading…' : 'Load more outbox events' }}
              </button>
              <span v-else class="text-[11px] text-mist-400">End of outbox stream · {{ outbox.length }} event{{ outbox.length === 1 ? '' : 's' }} shown</span>
            </div>
          </template>
        </section>
      </div>
    </div>
  </div>
</template>
