<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import Icon from './Icon.vue'
import Modal from './Modal.vue'
import Spinner from './Spinner.vue'
import { errorDetail, errorText } from '../lib/api'
import {
  datetimeLocalToRFC3339,
  orderedStatuses,
  statusLabel,
  statusStyle,
} from '../lib/format'
import {
  activeProject,
  activeProjectId,
  ensureWorkflow,
  principals,
  refreshProject,
  tasksCache,
  workflowCache,
} from '../lib/store'
import { addTaskState, closeAddTask } from '../lib/taskModal'
import { createTaskInProject } from '../lib/taskActions'
import { toastError, toastSuccess, toastWarning } from '../lib/toast'

const title = ref('')
const description = ref('')
const status = ref('')
const priority = ref(2)
const assignee = ref('')
const dueLocal = ref('')
const parentId = ref('')
const error = ref('')
const pending = ref(false)
const titleRef = ref<HTMLInputElement | null>(null)

const projectId = computed(() => activeProjectId.value)
const project = computed(() => activeProject.value)
const tasks = computed(() => (projectId.value ? (tasksCache[projectId.value]?.tasks ?? []) : []))
const workflow = computed(() => (projectId.value ? (workflowCache[projectId.value]?.workflow ?? null) : null))
const states = computed(() => orderedStatuses(workflow.value, tasks.value))
const initialStatus = computed(() => workflow.value?.definition.initial_state ?? states.value[0]?.name ?? 'todo')

const parentPreset = computed(() => (addTaskState.parentTaskId ? tasks.value.find((t) => t.id === addTaskState.parentTaskId) : null))
const parentLocked = computed(() => !!addTaskState.parentTaskId)

const parentOptions = computed(() =>
  tasks.value.slice().sort((a, b) => a.title.localeCompare(b.title)),
)

watch(
  () => addTaskState.open,
  (open) => {
    if (!open) return
    title.value = ''
    description.value = ''
    priority.value = 2
    assignee.value = ''
    dueLocal.value = ''
    parentId.value = addTaskState.parentTaskId ?? ''
    error.value = ''
    pending.value = false
    const list = states.value
    const target = addTaskState.targetStatus
    status.value = target && list.some((s) => s.name === target) ? target : initialStatus.value
    if (projectId.value) void ensureWorkflow(projectId.value).catch(() => undefined)
    nextTick(() => titleRef.value?.focus())
  },
)

function close() {
  if (pending.value) return
  closeAddTask()
}

async function submit() {
  if (pending.value) return
  const pid = projectId.value
  if (!pid) {
    error.value = 'No project is selected.'
    return
  }
  const cleanTitle = title.value.trim()
  if (!cleanTitle) {
    error.value = 'Task title is required.'
    titleRef.value?.focus()
    return
  }
  pending.value = true
  error.value = ''
  const targetStatus = status.value
  try {
    const result = await createTaskInProject(
      pid,
      {
        title: cleanTitle,
        description: description.value,
        priority: priority.value,
        parent_task_id: parentId.value || undefined,
        assignee_principal_id: assignee.value || undefined,
        due_at: datetimeLocalToRFC3339(dueLocal.value),
      },
      targetStatus || null,
    )
    await refreshProject(pid)
    closeAddTask()
    if (result.transitionError) {
      toastWarning(
        `Task created in ${statusLabel(result.task.status)} — could not move to ${statusLabel(targetStatus)}`,
        result.transitionError,
      )
    } else if (result.moved) {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(result.task.status)}`)
    } else {
      toastSuccess('Task created', `“${result.task.title}” added in ${statusLabel(result.task.status)}`)
    }
  } catch (err) {
    error.value = errorText(err, 'Could not create task')
    toastError(error.value, errorDetail(err))
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <Modal
    :open="addTaskState.open"
    :title="parentPreset ? 'Add subtask' : 'Add task'"
    :subtitle="project ? project.name : 'Select a project first'"
    max-width="max-w-xl"
    :closeable="!pending"
    @close="close"
  >
    <form id="add-task-form" class="space-y-4" @submit.prevent="submit">
      <p v-if="parentPreset" class="flex items-center gap-2 rounded-lg border border-brand-500/30 bg-brand-500/10 px-3 py-2 text-xs text-mist-200">
        <Icon name="tasks" :size="14" class="shrink-0 text-brand-400" />
        <span class="min-w-0 truncate">
          Subtask of <span class="font-semibold text-mist-100">{{ parentPreset.title }}</span>
        </span>
      </p>

      <div>
        <label for="add-task-title" class="label">Task name</label>
        <input
          id="add-task-title"
          ref="titleRef"
          v-model="title"
          type="text"
          class="input"
          placeholder="What needs to be done?"
          maxlength="500"
          autocomplete="off"
          :disabled="pending"
        />
      </div>

      <div>
        <label for="add-task-description" class="label">Description <span class="normal-case opacity-60">(optional)</span></label>
        <textarea
          id="add-task-description"
          v-model="description"
          class="input min-h-[70px] resize-y"
          rows="3"
          placeholder="Add context, acceptance criteria or links…"
          :disabled="pending"
        ></textarea>
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div>
          <label for="add-task-status" class="label">Status</label>
          <select id="add-task-status" v-model="status" class="input" :disabled="pending || states.length === 0">
            <option v-for="s in states" :key="s.name" :value="s.name">{{ statusStyle(s.name).label }}</option>
          </select>
          <p v-if="status && status !== initialStatus" class="mt-1 text-[11px] text-mist-400">
            Created in <span class="text-mist-300">{{ statusLabel(initialStatus) }}</span> then moved to
            <span class="text-mist-300">{{ statusLabel(status) }}</span>.
          </p>
        </div>
        <div>
          <label for="add-task-priority" class="label">Priority</label>
          <select id="add-task-priority" v-model.number="priority" class="input" :disabled="pending">
            <option :value="4">Urgent</option>
            <option :value="3">High</option>
            <option :value="2">Normal</option>
            <option :value="1">Low</option>
            <option :value="0">None</option>
          </select>
        </div>
        <div>
          <label for="add-task-assignee" class="label">Assignee</label>
          <select id="add-task-assignee" v-model="assignee" class="input" :disabled="pending">
            <option value="">Unassigned</option>
            <option v-for="p in principals" :key="p.id" :value="p.id">
              {{ p.display_name }}{{ p.kind === 'agent' ? ' (agent)' : '' }}
            </option>
          </select>
        </div>
        <div>
          <label for="add-task-due" class="label">Due date <span class="normal-case opacity-60">(optional)</span></label>
          <input id="add-task-due" v-model="dueLocal" type="datetime-local" class="input" :disabled="pending" />
        </div>
      </div>

      <div v-if="!parentLocked">
        <label for="add-task-parent" class="label">Parent task <span class="normal-case opacity-60">(optional)</span></label>
        <select id="add-task-parent" v-model="parentId" class="input" :disabled="pending">
          <option value="">None — top-level task</option>
          <option v-for="t in parentOptions" :key="t.id" :value="t.id">{{ t.title }}</option>
        </select>
      </div>

      <p v-if="error" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
        {{ error }}
      </p>
    </form>
    <template #footer>
      <button type="button" class="btn btn-ghost" :disabled="pending" @click="close">Cancel</button>
      <button type="submit" form="add-task-form" class="btn btn-primary" :disabled="pending || !projectId">
        <Spinner v-if="pending" :size="14" />
        {{ pending ? 'Creating…' : parentPreset ? 'Create subtask' : 'Create task' }}
      </button>
    </template>
  </Modal>
</template>
