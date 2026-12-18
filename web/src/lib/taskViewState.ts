import { reactive } from 'vue'

export type GroupMode = 'status' | 'subtasks'
export type TaskViewMode = 'list' | 'board'

export const taskViewState = reactive({
  groupMode: 'status' as GroupMode,
  search: '',
  assignee: '',
  priority: '' as string,
  status: '',
  resetExpanded: 0,
})

export function filtersAreActive(): boolean {
  return !!(taskViewState.search.trim() || taskViewState.assignee || taskViewState.priority !== '' || taskViewState.status)
}

export function clearTaskFilters() {
  taskViewState.search = ''
  taskViewState.assignee = ''
  taskViewState.priority = ''
  taskViewState.status = ''
}
