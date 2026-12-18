import { reactive } from 'vue'

export const addTaskState = reactive<{
  open: boolean
  parentTaskId: string | null
  targetStatus: string | null
}>({
  open: false,
  parentTaskId: null,
  targetStatus: null,
})

export function openAddTask(opts?: { parentTaskId?: string | null; targetStatus?: string | null }) {
  addTaskState.parentTaskId = opts?.parentTaskId ?? null
  addTaskState.targetStatus = opts?.targetStatus ?? null
  addTaskState.open = true
}

export function closeAddTask() {
  addTaskState.open = false
}
