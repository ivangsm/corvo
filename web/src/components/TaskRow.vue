<script setup lang="ts">
import { computed } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import PriorityBadge from './PriorityBadge.vue'
import StatusIcon from './StatusIcon.vue'
import { formatDate, parseDate, tagChipStyle } from '../lib/format'
import { principalName, tagsCache } from '../lib/store'
import type { Task } from '../lib/types'

defineOptions({ name: 'TaskRow' })

const props = withDefaults(
  defineProps<{
    task: Task
    depth?: number
    hasChildren?: boolean
    expanded?: boolean
    childrenCount?: number
    dragging?: boolean
    dropPosition?: 'before' | 'after' | null
  }>(),
  { depth: 0, hasChildren: false, expanded: false, childrenCount: 0, dragging: false, dropPosition: null },
)

const emit = defineEmits<{
  (e: 'open', id: string): void
  (e: 'toggleExpand', id: string): void
  (e: 'addSubtask', task: Task): void
  (e: 'dragStart', event: DragEvent, task: Task, depth: number): void
  (e: 'dragOver', event: DragEvent, task: Task, depth: number): void
  (e: 'dragLeave', event: DragEvent): void
  (e: 'drop', event: DragEvent, task: Task, depth: number): void
  (e: 'dragEnd'): void
}>()

const assigneeName = computed(() => (props.task.assignee_principal_id ? principalName(props.task.assignee_principal_id) : ''))
const dueDate = computed(() => parseDate(props.task.due_at))
const dueLabel = computed(() => (props.task.due_at ? formatDate(props.task.due_at) : ''))
const isOverdue = computed(() => {
  const d = dueDate.value
  if (!d) return false
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  return d.getTime() < today.getTime()
})
const hasDescription = computed(() => !!props.task.description?.trim())
const taskTags = computed(() => props.task.tags ?? [])
const tagCatalog = computed(() => tagsCache[props.task.project_id]?.tags ?? [])
</script>

<template>
  <div class="relative">
    <div
      v-if="dropPosition === 'before'"
      class="pointer-events-none absolute inset-x-3 top-0 z-20 h-0.5 rounded-full bg-brand-400"
      aria-hidden="true"
    />
    <div
      class="group flex cursor-pointer items-center border-b border-ink-700/40 text-[13px] transition-colors hover:bg-ink-750/60"
      :class="[
        depth > 0 ? 'bg-ink-850/30' : '',
        dragging ? 'opacity-40' : '',
      ]"
      :data-task-id="task.id"
      :data-depth="depth"
      draggable="true"
      @click="emit('open', task.id)"
      @dragstart="emit('dragStart', $event, task, depth)"
      @dragover="emit('dragOver', $event, task, depth)"
      @dragleave="emit('dragLeave', $event)"
      @drop="emit('drop', $event, task, depth)"
      @dragend="emit('dragEnd')"
    >
      <!-- Name column -->
      <div class="flex min-w-0 flex-1 items-center gap-1 py-2 pr-2" :style="{ paddingLeft: 6 + depth * 24 + 'px' }">
        <span
          class="hidden shrink-0 cursor-grab text-ink-500 opacity-0 transition-opacity group-hover:opacity-100 active:cursor-grabbing sm:inline-flex"
          title="Drag to reorder or move"
          aria-hidden="true"
        >
          <Icon name="gripVertical" :size="14" />
        </span>

        <button
          v-if="hasChildren"
          type="button"
          class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-mist-100"
          :aria-expanded="expanded"
          :aria-label="`${expanded ? 'Collapse' : 'Expand'} subtasks of ${task.title}`"
          :title="`${expanded ? 'Collapse' : 'Expand'} ${childrenCount} subtask${childrenCount === 1 ? '' : 's'}`"
          @click.stop="emit('toggleExpand', task.id)"
        >
          <Icon :name="expanded ? 'chevronDown' : 'chevronRight'" :size="15" />
        </button>
        <span v-else class="inline-flex h-6 w-6 shrink-0 items-center justify-center" aria-hidden="true"></span>

        <StatusIcon :status="task.status" :size="16" />

        <button
          type="button"
          class="min-w-0 flex-1 truncate px-1 text-left font-medium text-mist-100 transition-colors hover:text-white"
          :title="`${task.title} — click to open details`"
          @click.stop="emit('open', task.id)"
        >
          {{ task.title }}
        </button>

        <span v-if="hasDescription" class="hidden shrink-0 text-mist-400/80 sm:inline-flex" title="Has description" aria-hidden="true">
          <Icon name="alignLeft" :size="13" />
        </span>

        <span v-if="taskTags.length > 0" class="hidden shrink-0 items-center gap-1 md:inline-flex">
          <span
            v-for="tag in taskTags.slice(0, 3)"
            :key="tag"
            class="max-w-[92px] truncate rounded-full px-1.5 py-[1px] text-[10px] font-medium"
            :style="tagChipStyle(tag, tagCatalog)"
            :title="tag"
          >
            {{ tag }}
          </span>
          <span
            v-if="taskTags.length > 3"
            class="rounded-full bg-ink-700/80 px-1.5 py-[1px] text-[10px] font-medium text-mist-300"
            :title="taskTags.slice(3).join(', ')"
          >
            +{{ taskTags.length - 3 }}
          </span>
        </span>

        <span
          v-if="childrenCount > 0"
          class="hidden shrink-0 items-center gap-0.5 rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[10px] font-medium text-mist-300 tabular-nums sm:inline-flex"
          :title="`${childrenCount} subtask${childrenCount === 1 ? '' : 's'}`"
        >
          <Icon name="tasks" :size="11" />
          {{ childrenCount }}
        </span>

        <span class="hidden shrink-0 items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 sm:flex">
          <button
            type="button"
            class="inline-flex h-6 w-6 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-brand-400"
            :aria-label="`Add subtask to ${task.title}`"
            title="Add subtask"
            @click.stop="emit('addSubtask', task)"
          >
            <Icon name="plus" :size="14" />
          </button>
          <button
            type="button"
            class="inline-flex h-6 w-6 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-700 hover:text-mist-100"
            :aria-label="`Open details for ${task.title}`"
            title="Open task details"
            @click.stop="emit('open', task.id)"
          >
            <Icon name="edit" :size="13" />
          </button>
        </span>
      </div>

      <!-- Assignee -->
      <div class="flex w-[132px] shrink-0 items-center gap-1.5 py-2 pr-2">
        <template v-if="task.assignee_principal_id">
          <Avatar :name="assigneeName" :seed="task.assignee_principal_id" :size="22" />
          <span class="truncate text-xs text-mist-300" :title="assigneeName">{{ assigneeName }}</span>
        </template>
        <span v-else class="flex min-w-0 items-center gap-1.5 text-xs text-mist-400" title="Unassigned">
          <span class="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-full border border-dashed border-ink-500 text-mist-400">
            <Icon name="user" :size="12" />
          </span>
          <span class="hidden truncate lg:inline">Unassigned</span>
        </span>
      </div>

      <!-- Due date -->
      <div
        class="hidden w-[118px] shrink-0 items-center gap-1.5 py-2 pr-2 text-xs md:flex"
        :class="isOverdue ? 'text-red-300' : task.due_at ? 'text-mist-300' : 'text-mist-400'"
        :title="task.due_at ? `Due ${new Date(task.due_at).toLocaleString()}` : 'No due date'"
      >
        <Icon name="calendar" :size="13" class="shrink-0 opacity-80" />
        <span class="truncate">{{ task.due_at ? dueLabel : '—' }}</span>
      </div>

      <!-- Priority -->
      <div class="flex w-[96px] shrink-0 items-center py-2 pr-3">
        <PriorityBadge :value="task.priority" :size="13" />
      </div>
    </div>
    <div
      v-if="dropPosition === 'after'"
      class="pointer-events-none absolute inset-x-3 bottom-0 z-20 h-0.5 rounded-full bg-brand-400"
      aria-hidden="true"
    />
  </div>
</template>
