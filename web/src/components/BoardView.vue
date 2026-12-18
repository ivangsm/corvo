<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import PriorityBadge from './PriorityBadge.vue'
import Spinner from './Spinner.vue'
import StatusPill from './StatusPill.vue'
import { apiPost, errorDetail, errorText } from '../lib/api'
import {
  formatDate,
  isLeaseActive,
  orderedStatuses,
  parseDate,
  shortId,
  statusLabel,
} from '../lib/format'
import { applyTask, principalName, refreshProject } from '../lib/store'
import { createTaskInProject } from '../lib/taskActions'
import { toastError, toastSuccess, toastWarning } from '../lib/toast'
import type { Task, Workflow } from '../lib/types'

const props = defineProps<{
  projectId: string
  tasks: Task[]
  allTasks: Task[]
  workflow: Workflow | null
}>()

const emit = defineEmits<{ (e: 'open', id: string): void }>()

const enc = encodeURIComponent

interface BoardColumn {
  name: string
  label: string
  wipLimit: number | null
  wipCount: number
  cards: Task[]
}

const columns = computed<BoardColumn[]>(() =>
  orderedStatuses(props.workflow, props.allTasks).map((def) => {
    const wipCount = props.allTasks.filter((t) => t.status === def.name).length
    return {
      name: def.name,
      label: def.label,
      wipLimit: def.wip_limit ?? null,
      wipCount,
      cards: props.tasks.filter((t) => t.status === def.name),
    }
  }),
)

const childCounts = computed<Map<string, number>>(() => {
  const map = new Map<string, number>()
  for (const t of props.allTasks) {
    if (!t.parent_task_id) continue
    map.set(t.parent_task_id, (map.get(t.parent_task_id) ?? 0) + 1)
  }
  return map
})

const dragTaskId = ref<string | null>(null)
const dragOverStatus = ref<string | null>(null)
const pendingMoveId = ref<string | null>(null)

const addStatus = ref<string | null>(null)
const addTitle = ref('')
const addPending = ref(false)
const addError = ref('')

function isOverdue(task: Task): boolean {
  const d = parseDate(task.due_at)
  if (!d) return false
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  return d.getTime() < today.getTime()
}

function assigneeLabel(task: Task): string {
  return task.assignee_principal_id ? principalName(task.assignee_principal_id) : 'Unassigned'
}

function wipState(col: BoardColumn): 'ok' | 'limit' | 'over' {
  if (col.wipLimit == null) return 'ok'
  if (col.wipCount > col.wipLimit) return 'over'
  if (col.wipCount >= col.wipLimit) return 'limit'
  return 'ok'
}

/* ------------------------------- DnD ------------------------------- */

function onDragStart(e: DragEvent, task: Task) {
  if (pendingMoveId.value) {
    e.preventDefault()
    return
  }
  dragTaskId.value = task.id
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', task.id)
  }
}

function onDragEnd() {
  dragTaskId.value = null
  dragOverStatus.value = null
}

function onDragOver(e: DragEvent, name: string) {
  if (!dragTaskId.value) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  if (dragOverStatus.value !== name) dragOverStatus.value = name
}

function onDragLeave(e: DragEvent, name: string) {
  const current = e.currentTarget as HTMLElement | null
  const related = e.relatedTarget as Node | null
  if (current && related && current.contains(related)) return
  if (dragOverStatus.value === name) dragOverStatus.value = null
}

async function onDrop(e: DragEvent, column: BoardColumn) {
  e.preventDefault()
  const taskId = dragTaskId.value || e.dataTransfer?.getData('text/plain') || ''
  dragTaskId.value = null
  dragOverStatus.value = null
  if (!taskId) return
  const task = props.allTasks.find((t) => t.id === taskId) ?? props.tasks.find((t) => t.id === taskId)
  if (!task || task.status === column.name) return
  await moveTask(task, column.name)
}

async function moveTask(task: Task, toStatus: string) {
  if (pendingMoveId.value) return
  const projectId = props.projectId
  const body: Record<string, unknown> = { to_status: toStatus }
  const lease = isLeaseActive(task) && task.lease_id ? task.lease_id : ''
  if (lease) body['lease_id'] = lease
  pendingMoveId.value = task.id
  try {
    const updated = await apiPost<Task>(`/v1/projects/${enc(projectId)}/tasks/${enc(task.id)}/transition`, body)
    applyTask(projectId, updated)
    toastSuccess(`Moved to ${statusLabel(toStatus)}`, task.title)
    await refreshProject(projectId)
  } catch (err) {
    const message = errorText(err, 'Could not move task')
    toastError(`Could not move “${task.title}” to ${statusLabel(toStatus)}: ${message}`, errorDetail(err))
    await refreshProject(projectId)
  } finally {
    pendingMoveId.value = null
  }
}

/* ---------------------------- Quick add ---------------------------- */

function toggleAdd(name: string) {
  if (addPending.value) return
  if (addStatus.value === name) {
    addStatus.value = null
    return
  }
  addStatus.value = name
  addTitle.value = ''
  addError.value = ''
  nextTick(() => {
    const el = document.getElementById('board-add-input') as HTMLInputElement | null
    el?.focus()
  })
}

function cancelAdd() {
  if (addPending.value) return
  addStatus.value = null
  addTitle.value = ''
  addError.value = ''
}

async function submitAdd(column: BoardColumn) {
  if (addPending.value) return
  const title = addTitle.value.trim()
  if (!title) {
    const el = document.getElementById('board-add-input') as HTMLInputElement | null
    el?.focus()
    return
  }
  addPending.value = true
  addError.value = ''
  try {
    const result = await createTaskInProject(props.projectId, { title }, column.name)
    await refreshProject(props.projectId)
    addTitle.value = ''
    if (result.transitionError) {
      toastWarning(
        `Task created in ${statusLabel(result.task.status)} — could not move to ${statusLabel(column.name)}`,
        result.transitionError,
      )
    } else if (result.moved) {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(column.name)}`)
    } else {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(result.task.status)}`)
    }
  } catch (err) {
    addError.value = errorText(err, 'Could not create task')
    toastError(addError.value, errorDetail(err))
  } finally {
    addPending.value = false
    nextTick(() => {
      const el = document.getElementById('board-add-input') as HTMLInputElement | null
      el?.focus()
    })
  }
}
</script>

<template>
  <div class="flex h-full min-h-0 items-start gap-3 overflow-x-auto overflow-y-hidden px-4 pt-1 pb-4">
    <section
      v-for="col in columns"
      :key="col.name"
      class="flex max-h-full w-[264px] shrink-0 flex-col rounded-xl border border-ink-700/80 bg-ink-850/70 transition-shadow"
      :class="dragOverStatus === col.name ? 'ring-2 ring-brand-500/70' : ''"
      :aria-label="`${col.label} column`"
    >
      <!-- Column header -->
      <header class="flex shrink-0 items-center gap-2 px-3 pt-3 pb-2">
        <StatusPill :status="col.name" size="sm" />
        <span class="rounded-md bg-ink-700/80 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums">
          {{ col.cards.length }}
        </span>
        <span
          v-if="col.wipLimit != null"
          class="chip"
          :class="
            wipState(col) === 'ok'
              ? 'bg-ink-700/60 text-mist-300 ring-1 ring-ink-600'
              : wipState(col) === 'limit'
                ? 'bg-amber-500/15 text-amber-300 ring-1 ring-amber-500/30'
                : 'bg-red-500/15 text-red-300 ring-1 ring-red-500/30'
          "
          :title="`Work-in-progress limit: ${col.wipCount} of ${col.wipLimit} tasks in this status`"
        >
          WIP {{ col.wipCount }}/{{ col.wipLimit }}
        </span>
        <span class="flex-1"></span>
        <button
          type="button"
          class="inline-flex h-6 w-6 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-brand-400"
          :aria-label="`Add task to ${col.label}`"
          :title="`Add task to ${col.label}`"
          @click="toggleAdd(col.name)"
        >
          <Icon :name="addStatus === col.name ? 'x' : 'plus'" :size="15" />
        </button>
      </header>

      <!-- Cards / drop zone -->
      <div
        class="min-h-[110px] flex-1 space-y-2 overflow-y-auto px-2.5 pt-0.5 pb-2.5"
        :class="dragOverStatus === col.name ? 'bg-brand-500/[0.06]' : ''"
        @dragover="onDragOver($event, col.name)"
        @dragenter.prevent
        @dragleave="onDragLeave($event, col.name)"
        @drop="onDrop($event, col)"
      >
        <!-- Quick add composer -->
        <div v-if="addStatus === col.name" class="rounded-xl border border-brand-500/40 bg-ink-800 p-2.5">
          <input
            id="board-add-input"
            v-model="addTitle"
            type="text"
            class="input input-sm"
            :placeholder="`Task title for ${col.label}…`"
            maxlength="500"
            autocomplete="off"
            :disabled="addPending"
            aria-label="New task title"
            @keydown.enter.prevent="submitAdd(col)"
            @keydown.esc.prevent="cancelAdd"
          />
          <p v-if="addError" class="mt-1.5 text-[11px] text-red-300" role="alert">{{ addError }}</p>
          <div class="mt-2 flex items-center gap-1.5">
            <button type="button" class="btn btn-primary btn-sm" :disabled="addPending || !addTitle.trim()" @click="submitAdd(col)">
              <Spinner v-if="addPending" :size="12" />
              Add
            </button>
            <button type="button" class="btn btn-ghost btn-sm" :disabled="addPending" @click="cancelAdd">Cancel</button>
          </div>
        </div>

        <!-- Task cards -->
        <article
          v-for="task in col.cards"
          :key="task.id"
          class="group cursor-grab rounded-xl border border-ink-700 bg-ink-800 p-2.5 text-left shadow-sm transition-all select-none hover:border-ink-600 hover:bg-ink-750 active:cursor-grabbing"
          :class="[
            dragTaskId === task.id ? 'opacity-40' : '',
            pendingMoveId === task.id ? 'pointer-events-none opacity-50' : '',
          ]"
          draggable="true"
          role="button"
          tabindex="0"
          :aria-label="`Open task ${task.title}`"
          :data-task-id="task.id"
          @dragstart="onDragStart($event, task)"
          @dragend="onDragEnd"
          @click="emit('open', task.id)"
          @keydown.enter.prevent="emit('open', task.id)"
          @keydown.space.prevent="emit('open', task.id)"
        >
          <div class="mb-1.5 flex items-center gap-1.5">
            <PriorityBadge :value="task.priority" :size="12" />
            <span class="flex-1"></span>
            <span v-if="pendingMoveId === task.id" class="inline-flex text-mist-400"><Spinner :size="12" /></span>
            <span
              v-if="task.parent_task_id"
              class="chip bg-ink-700/70 text-mist-400"
              :title="`Subtask of ${shortId(task.parent_task_id)}`"
            >
              <Icon name="tasks" :size="11" /> Subtask
            </span>
            <Icon name="gripVertical" :size="13" class="text-ink-500 opacity-0 transition-opacity group-hover:opacity-100" />
          </div>

          <h4 class="text-[13px] leading-snug font-medium break-words text-mist-100">{{ task.title }}</h4>

          <div class="mt-2.5 flex items-center gap-2">
            <template v-if="task.assignee_principal_id">
              <Avatar :name="assigneeLabel(task)" :seed="task.assignee_principal_id" :size="22" :title="assigneeLabel(task)" />
            </template>
            <template v-else>
              <span
                class="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full border border-dashed border-ink-500 text-mist-400"
                title="Unassigned"
              >
                <Icon name="user" :size="12" />
              </span>
            </template>

            <span
              v-if="task.due_at"
              class="inline-flex items-center gap-1 text-[11px]"
              :class="isOverdue(task) ? 'text-red-300' : 'text-mist-400'"
              :title="`Due ${new Date(task.due_at).toLocaleString()}`"
            >
              <Icon name="calendar" :size="12" />
              {{ formatDate(task.due_at) }}
            </span>

            <span class="flex-1"></span>

            <span
              v-if="(childCounts.get(task.id) ?? 0) > 0"
              class="inline-flex items-center gap-1 text-[11px] text-mist-400"
              :title="`${childCounts.get(task.id)} subtask${childCounts.get(task.id) === 1 ? '' : 's'}`"
            >
              <Icon name="tasks" :size="12" />
              {{ childCounts.get(task.id) }}
            </span>
          </div>
        </article>

        <!-- Empty column state -->
        <div
          v-if="col.cards.length === 0 && addStatus !== col.name"
          class="rounded-lg border border-dashed border-ink-700/90 px-3 py-6 text-center text-[11px] text-mist-400/80"
        >
          {{ dragTaskId ? 'Drop here to move to ' + col.label : 'No tasks — drag a card here or click + to add one.' }}
        </div>
      </div>
    </section>
  </div>
</template>
