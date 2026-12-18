<script setup lang="ts">
import { computed } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import PriorityBadge from './PriorityBadge.vue'
import StatusPill from './StatusPill.vue'
import { formatDate, parseDate } from '../lib/format'
import { principalName } from '../lib/store'
import type { Task } from '../lib/types'

defineOptions({ name: 'TaskRow' })

const props = withDefaults(
  defineProps<{
    task: Task
    depth?: number
    childrenMap: Map<string, Task[]>
    expanded: Record<string, boolean>
  }>(),
  { depth: 0 },
)

const emit = defineEmits<{ (e: 'open', id: string): void; (e: 'subtask', task: Task): void }>()

const children = computed<Task[]>(() => props.childrenMap.get(props.task.id) ?? [])
const hasChildren = computed(() => children.value.length > 0)
const isExpanded = computed(() => !!props.expanded[props.task.id])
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

function toggleExpand() {
  props.expanded[props.task.id] = !props.expanded[props.task.id]
}
</script>

<template>
  <div>
    <div
      class="group flex cursor-pointer items-center border-b border-ink-700/40 text-[13px] transition-colors hover:bg-ink-750/60"
      :class="depth > 0 ? 'bg-ink-850/30' : ''"
      :data-task-id="task.id"
      :data-depth="depth"
      @click="emit('open', task.id)"
    >
      <!-- Name column -->
      <div class="flex min-w-0 flex-1 items-center gap-1.5 py-2 pr-3" :style="{ paddingLeft: 10 + depth * 24 + 'px' }">
        <span class="hidden shrink-0 text-ink-500 opacity-0 transition-opacity group-hover:opacity-100 sm:inline-flex" aria-hidden="true">
          <Icon name="gripVertical" :size="14" />
        </span>
        <button
          v-if="hasChildren"
          type="button"
          class="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-mist-400 transition-colors hover:bg-ink-700 hover:text-mist-100"
          :aria-expanded="isExpanded"
          :aria-label="`${isExpanded ? 'Collapse' : 'Expand'} subtasks of ${task.title}`"
          :title="`${isExpanded ? 'Collapse' : 'Expand'} ${children.length} subtask${children.length === 1 ? '' : 's'}`"
          @click.stop="toggleExpand"
        >
          <Icon :name="isExpanded ? 'chevronDown' : 'chevronRight'" :size="15" />
        </button>
        <span v-else class="inline-flex h-5 w-5 shrink-0 items-center justify-center" aria-hidden="true">
          <span class="h-1 w-1 rounded-full bg-ink-600"></span>
        </span>

        <StatusPill :status="task.status" size="xs" class="shrink-0" />

        <button
          type="button"
          class="min-w-0 flex-1 truncate text-left font-medium text-mist-100 transition-colors hover:text-white"
          :title="`${task.title} — click to open details`"
          @click.stop="emit('open', task.id)"
        >
          {{ task.title }}
        </button>

        <span
          v-if="hasChildren"
          class="hidden shrink-0 items-center gap-0.5 text-[11px] text-mist-400 tabular-nums sm:inline-flex"
          :title="`${children.length} subtask${children.length === 1 ? '' : 's'}`"
        >
          <Icon name="tasks" :size="12" />
          {{ children.length }}
        </span>
        <button
          type="button"
          class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-mist-400 opacity-0 transition-all group-hover:opacity-100 hover:bg-ink-700 hover:text-brand-400 focus-visible:opacity-100"
          :aria-label="`Add subtask to ${task.title}`"
          title="Add subtask"
          @click.stop="emit('subtask', task)"
        >
          <Icon name="plus" :size="14" />
        </button>
      </div>

      <!-- Assignee -->
      <div class="flex w-[148px] shrink-0 items-center gap-1.5 py-2 pr-2">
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
        class="hidden w-[128px] shrink-0 items-center gap-1.5 py-2 pr-2 text-xs md:flex"
        :class="isOverdue ? 'text-red-300' : task.due_at ? 'text-mist-300' : 'text-mist-400'"
        :title="task.due_at ? `Due ${new Date(task.due_at).toLocaleString()}` : 'No due date'"
      >
        <Icon name="calendar" :size="13" class="shrink-0 opacity-80" />
        <span class="truncate">{{ task.due_at ? dueLabel : '—' }}</span>
      </div>

      <!-- Priority -->
      <div class="flex w-[100px] shrink-0 items-center py-2 pr-3">
        <PriorityBadge :value="task.priority" :size="13" />
      </div>
    </div>

    <!-- Nested subtasks -->
    <template v-if="hasChildren && isExpanded">
      <TaskRow
        v-for="child in children"
        :key="child.id"
        :task="child"
        :depth="depth + 1"
        :children-map="childrenMap"
        :expanded="expanded"
        @open="(id) => emit('open', id)"
        @subtask="(t) => emit('subtask', t)"
      />
    </template>
  </div>
</template>
