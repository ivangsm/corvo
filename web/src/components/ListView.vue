<script setup lang="ts">
import { computed, nextTick, reactive, ref } from 'vue'
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'
import StatusPill from './StatusPill.vue'
import TaskRow from './TaskRow.vue'
import { errorDetail, errorText } from '../lib/api'
import { orderedStatuses, statusLabel, statusStyle } from '../lib/format'
import { refreshProject } from '../lib/store'
import { createTaskInProject } from '../lib/taskActions'
import type { GroupMode } from '../lib/taskViewState'
import { toastError, toastSuccess, toastWarning } from '../lib/toast'
import type { Task, Workflow } from '../lib/types'

const props = defineProps<{
  projectId: string
  tasks: Task[]
  allTasks: Task[]
  workflow: Workflow | null
  groupMode: GroupMode
  filtersActive: boolean
}>()

const emit = defineEmits<{
  (e: 'open', id: string): void
  (e: 'subtask', task: Task): void
  (e: 'clearFilters'): void
}>()

interface ListGroup {
  key: string
  kind: 'status' | 'sub'
  title: string
  statusName: string | null
  icon: string
  wipLimit: number | null
  wipCount: number
  rows: Task[]
}

const collapsed = reactive<Record<string, boolean>>({})
const expanded = reactive<Record<string, boolean>>({})

const quickAddKey = ref<string | null>(null)
const addTitle = ref('')
const addPending = ref(false)
const addError = ref('')

const childrenMap = computed<Map<string, Task[]>>(() => {
  const visibleIds = new Set(props.tasks.map((t) => t.id))
  const map = new Map<string, Task[]>()
  for (const t of props.tasks) {
    if (!t.parent_task_id || !visibleIds.has(t.parent_task_id)) continue
    const list = map.get(t.parent_task_id) ?? []
    list.push(t)
    map.set(t.parent_task_id, list)
  }
  return map
})

const statusGroups = computed<ListGroup[]>(() => {
  const visible = props.tasks
  const visibleIds = new Set(visible.map((t) => t.id))
  const topLevel = visible.filter((t) => !t.parent_task_id || !visibleIds.has(t.parent_task_id))
  const defs = orderedStatuses(props.workflow, props.allTasks)
  const out: ListGroup[] = []
  for (const def of defs) {
    const rows = topLevel.filter((t) => t.status === def.name)
    if (props.filtersActive && rows.length === 0) continue
    const wipCount = props.allTasks.filter((t) => t.status === def.name).length
    out.push({
      key: 'status:' + def.name,
      kind: 'status',
      title: def.label,
      statusName: def.name,
      icon: 'tasks',
      wipLimit: def.wip_limit ?? null,
      wipCount,
      rows,
    })
  }
  return out
})

const subtaskGroups = computed<ListGroup[]>(() => {
  const visible = props.tasks
  const visibleIds = new Set(visible.map((t) => t.id))
  const allIds = new Set(props.allTasks.map((t) => t.id))
  const topLevel = visible.filter((t) => !t.parent_task_id || !visibleIds.has(t.parent_task_id))
  const hasChildren = (t: Task) => (childrenMap.value.get(t.id)?.length ?? 0) > 0
  const parents = topLevel.filter((t) => hasChildren(t))
  const orphans = topLevel.filter((t) => !hasChildren(t) && !!t.parent_task_id && allIds.has(t.parent_task_id))
  const standalone = topLevel.filter((t) => !hasChildren(t) && !(t.parent_task_id && allIds.has(t.parent_task_id)))

  const out: ListGroup[] = []
  if (parents.length) {
    out.push({
      key: 'sub:parents',
      kind: 'sub',
      title: 'Parent tasks',
      statusName: null,
      icon: 'tasks',
      wipLimit: null,
      wipCount: 0,
      rows: parents,
    })
  }
  if (standalone.length || (parents.length === 0 && orphans.length === 0)) {
    out.push({
      key: 'sub:standalone',
      kind: 'sub',
      title: 'Standalone tasks',
      statusName: null,
      icon: 'list',
      wipLimit: null,
      wipCount: 0,
      rows: standalone,
    })
  }
  if (orphans.length) {
    out.push({
      key: 'sub:orphans',
      kind: 'sub',
      title: 'Subtasks of hidden parents',
      statusName: null,
      icon: 'layers',
      wipLimit: null,
      wipCount: 0,
      rows: orphans,
    })
  }
  // When a status filter hides every other status, keep an explicit empty section so
  // the user can still add a task from the group-level composer.
  if (out.length === 0 && !props.filtersActive) {
    out.push({
      key: 'sub:standalone',
      kind: 'sub',
      title: 'Standalone tasks',
      statusName: null,
      icon: 'list',
      wipLimit: null,
      wipCount: 0,
      rows: [],
    })
  }
  return out
})

const groups = computed<ListGroup[]>(() => (props.groupMode === 'status' ? statusGroups.value : subtaskGroups.value))

function isCollapsed(key: string): boolean {
  return !!collapsed[key]
}

function toggleGroup(key: string) {
  collapsed[key] = !collapsed[key]
  if (collapsed[key] && quickAddKey.value === key) {
    cancelQuickAdd()
  }
}

function wipExceeded(group: ListGroup): boolean {
  return group.wipLimit != null && group.wipCount >= group.wipLimit
}

function groupAddLabel(group: ListGroup): string {
  return group.kind === 'status' && group.statusName ? `Add task to ${statusStyle(group.statusName).label}` : 'Add task'
}

function startQuickAdd(key: string) {
  quickAddKey.value = key
  addTitle.value = ''
  addError.value = ''
  nextTick(() => {
    const el = document.getElementById('quick-add-input') as HTMLInputElement | null
    el?.focus()
  })
}

function cancelQuickAdd() {
  if (addPending.value) return
  quickAddKey.value = null
  addTitle.value = ''
  addError.value = ''
}

async function submitQuickAdd(group: ListGroup) {
  if (addPending.value) return
  const title = addTitle.value.trim()
  if (!title) {
    const el = document.getElementById('quick-add-input') as HTMLInputElement | null
    el?.focus()
    return
  }
  addPending.value = true
  addError.value = ''
  const target = group.kind === 'status' ? group.statusName : null
  try {
    const result = await createTaskInProject(props.projectId, { title }, target)
    await refreshProject(props.projectId)
    addTitle.value = ''
    if (result.transitionError && target) {
      toastWarning(
        `Task created in ${statusLabel(result.task.status)} — could not move to ${statusLabel(target)}`,
        result.transitionError,
      )
    } else if (result.moved && target) {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(target)}`)
    } else {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(result.task.status)}`)
    }
  } catch (err) {
    addError.value = errorText(err, 'Could not create task')
    toastError(addError.value, errorDetail(err))
  } finally {
    addPending.value = false
    nextTick(() => {
      const el = document.getElementById('quick-add-input') as HTMLInputElement | null
      el?.focus()
    })
  }
}

function collapseAll() {
  for (const g of groups.value) collapsed[g.key] = true
  for (const key of Object.keys(expanded)) expanded[key] = false
  cancelQuickAdd()
}

function expandAll() {
  for (const g of groups.value) collapsed[g.key] = false
  for (const t of props.tasks) {
    if ((childrenMap.value.get(t.id)?.length ?? 0) > 0) expanded[t.id] = true
  }
}

defineExpose({ collapseAll, expandAll })
</script>

<template>
  <div class="overflow-x-auto">
    <div class="min-w-[760px]">
      <!-- Column headers -->
      <div class="flex items-center border-b border-ink-700 bg-ink-900/80 px-3 py-2 table-head">
        <div class="min-w-0 flex-1 pl-[54px]">Name</div>
        <div class="w-[148px] shrink-0">Assignee</div>
        <div class="hidden w-[128px] shrink-0 md:block">Due date</div>
        <div class="w-[100px] shrink-0">Priority</div>
      </div>

      <!-- No matches -->
      <div v-if="groups.length === 0" class="flex flex-col items-center justify-center px-6 py-14 text-center">
        <span class="mb-3 flex h-11 w-11 items-center justify-center rounded-xl border border-ink-700 bg-ink-850 text-mist-400">
          <Icon name="filter" :size="19" />
        </span>
        <p class="text-sm font-semibold text-mist-100">No tasks match your filters</p>
        <p class="mt-1 text-xs text-mist-400">Try a different search term or clear the active filters.</p>
        <button type="button" class="btn btn-secondary btn-sm mt-4" @click="emit('clearFilters')">Clear filters</button>
      </div>

      <!-- Groups -->
      <section v-for="group in groups" :key="group.key" class="mb-2" :aria-label="group.title">
        <!-- Group header -->
        <div class="flex items-center gap-2 border-b border-ink-700/70 bg-ink-850/90 px-3 py-2">
          <button
            type="button"
            class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-mist-100"
            :aria-expanded="!isCollapsed(group.key)"
            :aria-label="`${isCollapsed(group.key) ? 'Expand' : 'Collapse'} ${group.title}`"
            @click="toggleGroup(group.key)"
          >
            <Icon :name="isCollapsed(group.key) ? 'chevronRight' : 'chevronDown'" :size="15" />
          </button>

          <StatusPill v-if="group.kind === 'status' && group.statusName" :status="group.statusName" size="sm" class="shrink-0" />
          <template v-else>
            <span class="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-ink-700 text-mist-300">
              <Icon :name="group.icon" :size="13" />
            </span>
            <span class="truncate text-[13px] font-semibold text-mist-100">{{ group.title }}</span>
          </template>

          <span class="rounded-md bg-ink-700/80 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">
            {{ group.rows.length }}
          </span>

          <span
            v-if="group.wipLimit != null"
            class="chip"
            :class="
              wipExceeded(group)
                ? 'bg-red-500/15 text-red-300 ring-1 ring-red-500/30'
                : 'bg-amber-500/10 text-amber-300 ring-1 ring-amber-500/25'
            "
            :title="`Work-in-progress limit: ${group.wipCount} of ${group.wipLimit} tasks in this status`"
          >
            WIP {{ group.wipCount }}/{{ group.wipLimit }}
          </span>

          <span class="min-w-0 flex-1"></span>
        </div>

        <!-- Rows -->
        <template v-if="!isCollapsed(group.key)">
          <TaskRow
            v-for="t in group.rows"
            :key="t.id"
            :task="t"
            :depth="0"
            :children-map="childrenMap"
            :expanded="expanded"
            @open="(id) => emit('open', id)"
            @subtask="(t) => emit('subtask', t)"
          />

          <div
            v-if="group.rows.length === 0 && quickAddKey !== group.key"
            class="border-b border-ink-700/40 px-4 py-2.5 text-xs text-mist-400/70 italic"
          >
            No tasks here yet.
          </div>

          <!-- Inline quick add composer -->
          <div
            v-if="quickAddKey === group.key"
            class="border-b border-ink-700/40 bg-ink-850/50 px-3 py-2"
          >
            <div class="flex flex-wrap items-center gap-2">
              <StatusPill
                v-if="group.kind === 'status' && group.statusName"
                :status="group.statusName"
                size="xs"
                class="shrink-0"
              />
              <input
                id="quick-add-input"
                v-model="addTitle"
                type="text"
                class="input input-sm min-w-[180px] flex-1"
                :placeholder="groupAddLabel(group) + '…'"
                maxlength="500"
                autocomplete="off"
                :disabled="addPending"
                aria-label="New task title"
                @keydown.enter.prevent="submitQuickAdd(group)"
                @keydown.esc.prevent="cancelQuickAdd"
              />
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="addPending || !addTitle.trim()"
                @click="submitQuickAdd(group)"
              >
                <Spinner v-if="addPending" :size="12" />
                Add
              </button>
              <button type="button" class="btn btn-ghost btn-sm" :disabled="addPending" @click="cancelQuickAdd">
                Cancel
              </button>
            </div>
            <p v-if="addError" class="mt-1.5 text-[11px] text-red-300" role="alert">{{ addError }}</p>
            <p v-else class="mt-1.5 text-[11px] text-mist-400">
              Press Enter to add.
              <template v-if="group.kind === 'status' && group.statusName && group.statusName !== workflow?.definition?.initial_state">
                Tasks are created in {{ statusLabel(workflow?.definition?.initial_state ?? '') }} and moved to
                {{ statusLabel(group.statusName) }}.
              </template>
            </p>
          </div>

          <!-- Add task trigger under group -->
          <button
            v-else
            type="button"
            class="flex w-full items-center gap-1.5 px-4 py-2 text-left text-xs font-medium text-mist-400 transition-colors hover:bg-ink-750/50 hover:text-brand-400"
            :aria-label="groupAddLabel(group)"
            @click="startQuickAdd(group.key)"
          >
            <Icon name="plus" :size="13" /> Add Task
          </button>
        </template>
      </section>
    </div>
  </div>
</template>
