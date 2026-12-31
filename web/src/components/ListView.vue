<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import Icon from './Icon.vue'
import InlineTaskComposer from './InlineTaskComposer.vue'
import StatusPill from './StatusPill.vue'
import TaskRow from './TaskRow.vue'
import { apiPost, errorDetail, errorText } from '../lib/api'
import { isLeaseActive, orderedStatuses, statusLabel, statusStyle } from '../lib/format'
import { applyTask, refreshProject } from '../lib/store'
import { createTaskInProject, reorderTasksInProject } from '../lib/taskActions'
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

interface FlatTaskRow {
  kind: 'task'
  key: string
  task: Task
  depth: number
  hasChildren: boolean
  childrenCount: number
}

interface FlatComposerRow {
  kind: 'composer'
  key: string
  parentId: string
  depth: number
  status: string
}

type FlatRow = FlatTaskRow | FlatComposerRow

interface DragState {
  taskId: string
  parentId: string | null
  status: string
  depth: number
}

const enc = encodeURIComponent

function storageKey(): string {
  return `corvo_list_collapsed_${props.projectId}`
}

function loadCollapsed(): Record<string, boolean> {
  try {
    if (typeof window === 'undefined') return {}
    const raw = window.localStorage.getItem(storageKey())
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== 'object') return {}
    const out: Record<string, boolean> = {}
    for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
      if (value === true) out[key] = true
    }
    return out
  } catch {
    return {}
  }
}

const collapsed = reactive<Record<string, boolean>>(loadCollapsed())
const expanded = reactive<Record<string, boolean>>({})

watch(
  collapsed,
  (value) => {
    try {
      if (typeof window !== 'undefined') window.localStorage.setItem(storageKey(), JSON.stringify(value))
    } catch {
      // ignore storage failures
    }
  },
  { deep: true },
)

const quickAddKey = ref<string | null>(null)
const addPending = ref(false)
const addError = ref('')

const subtaskTargetId = ref<string | null>(null)
const subtaskPending = ref(false)
const subtaskError = ref('')

const dragging = ref<DragState | null>(null)
const dropTarget = ref<{ taskId: string; position: 'before' | 'after' } | null>(null)
const groupDropKey = ref<string | null>(null)
const reorderPending = ref(false)

function compareTasks(a: Task, b: Task): number {
  const pa = a.position ?? 0
  const pb = b.position ?? 0
  if (pa !== pb) return pa - pb
  const ca = a.created_at ?? ''
  const cb = b.created_at ?? ''
  if (ca !== cb) return ca.localeCompare(cb)
  return a.id.localeCompare(b.id)
}

const childrenMap = computed<Map<string, Task[]>>(() => {
  const visibleIds = new Set(props.tasks.map((t) => t.id))
  const map = new Map<string, Task[]>()
  for (const t of props.tasks) {
    if (!t.parent_task_id || !visibleIds.has(t.parent_task_id)) continue
    const list = map.get(t.parent_task_id) ?? []
    list.push(t)
    map.set(t.parent_task_id, list)
  }
  for (const list of map.values()) list.sort(compareTasks)
  return map
})

const statusGroups = computed<ListGroup[]>(() => {
  const visible = props.tasks
  const visibleIds = new Set(visible.map((t) => t.id))
  const topLevel = visible.filter((t) => !t.parent_task_id || !visibleIds.has(t.parent_task_id))
  const defs = orderedStatuses(props.workflow, props.allTasks)
  const out: ListGroup[] = []
  for (const def of defs) {
    const rows = topLevel.filter((t) => t.status === def.name).sort(compareTasks)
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
  const parents = topLevel.filter((t) => hasChildren(t)).sort(compareTasks)
  const orphans = topLevel
    .filter((t) => !hasChildren(t) && !!t.parent_task_id && allIds.has(t.parent_task_id))
    .sort(compareTasks)
  const standalone = topLevel
    .filter((t) => !hasChildren(t) && !(t.parent_task_id && allIds.has(t.parent_task_id)))
    .sort(compareTasks)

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

const rowsByGroup = computed<Record<string, FlatRow[]>>(() => {
  const map: Record<string, FlatRow[]> = {}
  const composerTarget = subtaskTargetId.value
  const build = (task: Task, depth: number, out: FlatRow[]) => {
    const kids = childrenMap.value.get(task.id) ?? []
    out.push({
      kind: 'task',
      key: task.id,
      task,
      depth,
      hasChildren: kids.length > 0,
      childrenCount: kids.length,
    })
    if (kids.length > 0 && (expanded[task.id] || composerTarget === task.id)) {
      for (const kid of kids) build(kid, depth + 1, out)
    }
    if (composerTarget === task.id) {
      out.push({
        kind: 'composer',
        key: 'composer:' + task.id,
        parentId: task.id,
        depth: depth + 1,
        status: task.status,
      })
    }
  }
  for (const group of groups.value) {
    const out: FlatRow[] = []
    for (const row of group.rows) build(row, 0, out)
    map[group.key] = out
  }
  return map
})

function isCollapsed(key: string): boolean {
  return !!collapsed[key]
}

function toggleGroup(key: string) {
  collapsed[key] = !collapsed[key]
  if (collapsed[key] && quickAddKey.value === key) cancelQuickAdd()
}

function toggleTaskExpand(id: string) {
  const next = !expanded[id]
  expanded[id] = next
  if (!next && subtaskTargetId.value === id) cancelSubtask()
}

function wipExceeded(group: ListGroup): boolean {
  return group.wipLimit != null && group.wipCount >= group.wipLimit
}

function groupAddLabel(group: ListGroup): string {
  return group.kind === 'status' && group.statusName ? `Add task to ${statusStyle(group.statusName).label}` : 'Add task'
}

function startQuickAdd(key: string) {
  if (addPending.value) return
  quickAddKey.value = key
  addError.value = ''
}

function cancelQuickAdd() {
  if (addPending.value) return
  quickAddKey.value = null
  addError.value = ''
}

async function submitQuickAdd(group: ListGroup, title: string) {
  if (addPending.value) return
  const clean = title.trim()
  if (!clean) return
  addPending.value = true
  addError.value = ''
  const target = group.kind === 'status' ? group.statusName : null
  try {
    const result = await createTaskInProject(props.projectId, { title: clean }, target)
    await refreshProject(props.projectId)
    quickAddKey.value = null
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
  }
}

function startSubtask(task: Task) {
  if (subtaskPending.value || reorderPending.value) return
  subtaskTargetId.value = task.id
  subtaskError.value = ''
  expanded[task.id] = true
}

function cancelSubtask() {
  if (subtaskPending.value) return
  subtaskTargetId.value = null
  subtaskError.value = ''
}

async function submitSubtask(parentId: string, title: string) {
  if (subtaskPending.value) return
  const clean = title.trim()
  if (!clean) return
  const parent = props.allTasks.find((t) => t.id === parentId)
  subtaskPending.value = true
  subtaskError.value = ''
  try {
    const result = await createTaskInProject(
      props.projectId,
      { title: clean, parent_task_id: parentId },
      parent?.status ?? null,
    )
    await refreshProject(props.projectId)
    expanded[parentId] = true
    subtaskTargetId.value = null
    if (result.transitionError && parent?.status) {
      toastWarning(
        `Subtask created in ${statusLabel(result.task.status)} — could not move to ${statusLabel(parent.status)}`,
        result.transitionError,
      )
    } else {
      toastSuccess('Subtask created', `“${result.task.title}”`)
    }
  } catch (err) {
    subtaskError.value = errorText(err, 'Could not create subtask')
    toastError(subtaskError.value, errorDetail(err))
  } finally {
    subtaskPending.value = false
  }
}

function collapseAll() {
  for (const g of groups.value) collapsed[g.key] = true
  for (const key of Object.keys(expanded)) expanded[key] = false
  cancelQuickAdd()
  cancelSubtask()
}

function expandAll() {
  for (const g of groups.value) collapsed[g.key] = false
  for (const t of props.allTasks) {
    const hasVisibleKids = (childrenMap.value.get(t.id)?.length ?? 0) > 0
    if (hasVisibleKids) expanded[t.id] = true
  }
}

defineExpose({ collapseAll, expandAll })

/* ------------------------------ inline add ------------------------------ */

function quickAddStatus(group: ListGroup): string | null {
  if (group.kind === 'status' && group.statusName) return group.statusName
  return props.workflow?.definition?.initial_state ?? null
}

/* ------------------------------- drag & drop ------------------------------- */

function siblingsForTopLevel(status: string): Task[] {
  return props.allTasks
    .filter((t) => !t.parent_task_id && t.status === status)
    .slice()
    .sort(compareTasks)
}

function siblingsForParent(parentId: string | null): Task[] {
  return props.allTasks
    .filter((t) => (t.parent_task_id ?? null) === parentId)
    .slice()
    .sort(compareTasks)
}

function canDropOnTask(drag: DragState, target: Task, targetDepth: number): boolean {
  if (drag.taskId === target.id) return false
  if (drag.depth === 0) return targetDepth === 0
  return targetDepth === drag.depth && (target.parent_task_id ?? null) === drag.parentId
}

function reorderList(list: Task[], draggedId: string, targetId: string, position: 'before' | 'after'): Task[] | null {
  const dragged = list.find((t) => t.id === draggedId)
  if (!dragged) return null
  const without = list.filter((t) => t.id !== draggedId)
  const idx = without.findIndex((t) => t.id === targetId)
  if (idx < 0) return null
  const insertAt = position === 'before' ? idx : idx + 1
  return [...without.slice(0, insertAt), dragged, ...without.slice(insertAt)]
}

function clearDrag() {
  dragging.value = null
  dropTarget.value = null
  groupDropKey.value = null
}

function onDragStart(e: DragEvent, task: Task, depth: number) {
  if (reorderPending.value || subtaskPending.value) {
    e.preventDefault()
    return
  }
  dragging.value = {
    taskId: task.id,
    parentId: task.parent_task_id ?? null,
    status: task.status,
    depth,
  }
  dropTarget.value = null
  groupDropKey.value = null
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', task.id)
  }
}

function onDragOver(e: DragEvent, task: Task, depth: number) {
  const drag = dragging.value
  if (!drag || reorderPending.value) return
  if (!canDropOnTask(drag, task, depth)) {
    if (dropTarget.value?.taskId === task.id) dropTarget.value = null
    return
  }
  e.preventDefault()
  e.stopPropagation()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const position: 'before' | 'after' = e.clientY < rect.top + rect.height / 2 ? 'before' : 'after'
  if (dropTarget.value?.taskId !== task.id || dropTarget.value?.position !== position) {
    dropTarget.value = { taskId: task.id, position }
  }
  groupDropKey.value = null
}

function onDragLeave(e: DragEvent) {
  const row = e.currentTarget as HTMLElement | null
  const related = e.relatedTarget as Node | null
  if (row && related && row.contains(related)) return
  const taskId = row?.dataset?.taskId
  if (taskId && dropTarget.value?.taskId === taskId) dropTarget.value = null
}

function onDrop(e: DragEvent, task: Task, depth: number) {
  const drag = dragging.value
  if (!drag) return
  e.preventDefault()
  e.stopPropagation()
  const allowed = canDropOnTask(drag, task, depth)
  const position = dropTarget.value?.taskId === task.id ? dropTarget.value.position : 'after'
  clearDrag()
  if (!allowed) return
  if (drag.depth === 0) {
    if (drag.status !== task.status) {
      void moveTopLevelTask(drag.taskId, task.status, task.id, position)
    } else {
      void reorderTopLevel(drag.status, drag.taskId, task.id, position)
    }
    return
  }
  void reorderSubtask(drag.parentId, drag.taskId, task.id, position)
}

function onDragEnd() {
  clearDrag()
}

function onGroupDragOver(e: DragEvent, group: ListGroup) {
  const drag = dragging.value
  if (!drag || drag.depth !== 0 || reorderPending.value) return
  if (group.kind !== 'status' || !group.statusName) return
  e.preventDefault()
  e.stopPropagation()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  dropTarget.value = null
  groupDropKey.value = group.key
}

function onGroupDragLeave(e: DragEvent, group: ListGroup) {
  const el = e.currentTarget as HTMLElement | null
  const related = e.relatedTarget as Node | null
  if (el && related && el.contains(related)) return
  if (groupDropKey.value === group.key) groupDropKey.value = null
}

function onGroupDrop(e: DragEvent, group: ListGroup) {
  const drag = dragging.value
  if (!drag || drag.depth !== 0) return
  e.preventDefault()
  e.stopPropagation()
  clearDrag()
  if (group.kind !== 'status' || !group.statusName) return
  if (drag.status === group.statusName) {
    const list = siblingsForTopLevel(group.statusName)
    const dragged = list.find((t) => t.id === drag.taskId)
    if (dragged) void persistOrderSafely([...list.filter((t) => t.id !== drag.taskId), dragged])
    return
  }
  void moveTopLevelTask(drag.taskId, group.statusName, undefined, 'after')
}

async function persistOrder(ordered: Task[]): Promise<void> {
  const items = ordered.map((t, index) => ({ task_id: t.id, position: index }))
  ordered.forEach((task, index) => {
    if ((task.position ?? 0) !== index) applyTask(props.projectId, { ...task, position: index })
  })
  await reorderTasksInProject(props.projectId, items)
}

async function persistOrderSafely(ordered: Task[]): Promise<void> {
  if (reorderPending.value) return
  reorderPending.value = true
  try {
    await persistOrder(ordered)
  } catch (err) {
    toastError('Could not reorder tasks', errorDetail(err))
    await refreshProject(props.projectId).catch(() => undefined)
  } finally {
    reorderPending.value = false
  }
}

async function reorderTopLevel(status: string, draggedId: string, targetId: string, position: 'before' | 'after') {
  if (reorderPending.value) return
  const list = siblingsForTopLevel(status)
  const ordered = reorderList(list, draggedId, targetId, position)
  if (!ordered) return
  reorderPending.value = true
  try {
    await persistOrder(ordered)
  } catch (err) {
    toastError('Could not reorder tasks', errorDetail(err))
    await refreshProject(props.projectId).catch(() => undefined)
  } finally {
    reorderPending.value = false
  }
}

async function reorderSubtask(parentId: string | null, draggedId: string, targetId: string, position: 'before' | 'after') {
  if (reorderPending.value) return
  const list = siblingsForParent(parentId)
  const ordered = reorderList(list, draggedId, targetId, position)
  if (!ordered) return
  await persistOrderSafely(ordered)
}

async function moveTopLevelTask(
  taskId: string,
  toStatus: string,
  targetId: string | undefined,
  position: 'before' | 'after',
) {
  if (reorderPending.value) return
  const task = props.allTasks.find((t) => t.id === taskId)
  if (!task || task.status === toStatus) return
  reorderPending.value = true
  try {
    const body: Record<string, unknown> = { to_status: toStatus }
    if (isLeaseActive(task) && task.lease_id) body['lease_id'] = task.lease_id
    const updated = await apiPost<Task>(
      `/v1/projects/${enc(props.projectId)}/tasks/${enc(taskId)}/transition`,
      body,
    )
    applyTask(props.projectId, updated)
    const targetList = props.allTasks
      .filter((t) => !t.parent_task_id && t.status === toStatus && t.id !== taskId)
      .slice()
      .sort(compareTasks)
    let ordered: Task[]
    if (targetId) {
      const idx = targetList.findIndex((t) => t.id === targetId)
      const insertAt = idx < 0 ? targetList.length : idx + (position === 'after' ? 1 : 0)
      ordered = [...targetList.slice(0, insertAt), updated, ...targetList.slice(insertAt)]
    } else {
      ordered = [...targetList, updated]
    }
    await persistOrder(ordered)
    await refreshProject(props.projectId)
    toastSuccess(`Moved to ${statusLabel(toStatus)}`, task.title)
  } catch (err) {
    const message = errorText(err, 'Could not move task')
    toastError(`Could not move “${task.title}” to ${statusLabel(toStatus)}: ${message}`, errorDetail(err))
    await refreshProject(props.projectId).catch(() => undefined)
  } finally {
    reorderPending.value = false
  }
}
</script>

<template>
  <div class="overflow-x-auto">
    <div class="min-w-[760px]">
      <!-- Column headers -->
      <div class="flex items-center border-b border-ink-700 bg-ink-900/80 px-3 py-2 table-head">
        <div class="min-w-0 flex-1 pl-[54px]">Name</div>
        <div class="w-[132px] shrink-0">Assignee</div>
        <div class="hidden w-[118px] shrink-0 md:block">Due date</div>
        <div class="w-[96px] shrink-0">Priority</div>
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
        <div
          class="flex items-center gap-2 border-b border-ink-700/70 bg-ink-850/90 px-3 py-2 transition-colors"
          :class="groupDropKey === group.key ? 'bg-brand-500/10 ring-1 ring-inset ring-brand-500/40' : ''"
          @dragover="onGroupDragOver($event, group)"
          @dragleave="onGroupDragLeave($event, group)"
          @drop="onGroupDrop($event, group)"
        >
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
          <button
            type="button"
            class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-brand-400"
            :aria-label="groupAddLabel(group)"
            :title="groupAddLabel(group)"
            @click="quickAddKey === group.key ? cancelQuickAdd() : startQuickAdd(group.key)"
          >
            <Icon :name="quickAddKey === group.key ? 'x' : 'plus'" :size="14" />
          </button>
        </div>

        <!-- Collapsed / empty drop zone -->
        <div
          v-if="isCollapsed(group.key)"
          class="border-b border-ink-700/40 px-4 py-1.5 text-[11px] text-mist-400/70"
          :class="groupDropKey === group.key ? 'bg-brand-500/[0.08] text-brand-300' : ''"
          @dragover="onGroupDragOver($event, group)"
          @dragleave="onGroupDragLeave($event, group)"
          @drop="onGroupDrop($event, group)"
        >
          <span v-if="dragging && dragging.depth === 0 && group.kind === 'status' && group.statusName && dragging.status !== group.statusName">
            Drop here to move to {{ statusStyle(group.statusName).label }}
          </span>
          <span v-else>{{ group.rows.length }} task{{ group.rows.length === 1 ? '' : 's' }} hidden</span>
        </div>

        <!-- Rows -->
        <template v-if="!isCollapsed(group.key)">
          <template v-for="row in rowsByGroup[group.key] ?? []" :key="row.key">
            <TaskRow
              v-if="row.kind === 'task'"
              :task="row.task"
              :depth="row.depth"
              :has-children="row.hasChildren"
              :expanded="!!expanded[row.task.id]"
              :children-count="row.childrenCount"
              :dragging="dragging?.taskId === row.task.id"
              :drop-position="dropTarget?.taskId === row.task.id ? dropTarget.position : null"
              @open="(id) => emit('open', id)"
              @toggle-expand="toggleTaskExpand"
              @add-subtask="startSubtask"
              @drag-start="onDragStart"
              @drag-over="onDragOver"
              @drag-leave="onDragLeave"
              @drop="onDrop"
              @drag-end="onDragEnd"
            />
            <InlineTaskComposer
              v-else
              :status="row.status"
              :pending="subtaskPending"
              :error="subtaskError"
              :indent="row.depth"
              placeholder="Task Name"
              submit-label="Save"
              @submit="(title) => submitSubtask(row.parentId, title)"
              @cancel="cancelSubtask"
            />
          </template>

          <div
            v-if="group.rows.length === 0 && quickAddKey !== group.key && !dragging"
            class="border-b border-ink-700/40 px-4 py-2.5 text-xs text-mist-400/70 italic"
          >
            No tasks here yet.
          </div>

          <div
            v-if="group.rows.length === 0"
            class="border-b border-ink-700/40 transition-colors"
            :class="groupDropKey === group.key ? 'bg-brand-500/[0.08]' : ''"
            @dragover="onGroupDragOver($event, group)"
            @dragleave="onGroupDragLeave($event, group)"
            @drop="onGroupDrop($event, group)"
          >
            <span
              v-if="dragging && dragging.depth === 0 && group.kind === 'status' && group.statusName && dragging.status !== group.statusName"
              class="block px-4 py-2.5 text-xs text-brand-300"
            >
              Drop here to move to {{ statusStyle(group.statusName).label }}
            </span>
          </div>

          <!-- Inline quick add composer -->
          <InlineTaskComposer
            v-if="quickAddKey === group.key"
            :status="quickAddStatus(group)"
            :pending="addPending"
            :error="addError"
            :placeholder="group.kind === 'status' && group.statusName ? `Task Name — ${statusStyle(group.statusName).label}` : 'Task Name'"
            submit-label="Save"
            @submit="(title) => submitQuickAdd(group, title)"
            @cancel="cancelQuickAdd"
          />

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
