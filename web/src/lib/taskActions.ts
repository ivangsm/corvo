import { apiPatch, apiPost, apiPut, errorText } from './api'
import { isLeaseActive, statusLabel } from './format'
import { applyTask, workflowCache } from './store'
import type { Task, TransitionDef } from './types'

export interface CreateTaskPayload {
  title: string
  description?: string
  priority?: number
  parent_task_id?: string
  assignee_principal_id?: string
  due_at?: string
}

export interface CreateTaskResult {
  task: Task
  moved: boolean
  transitionError?: string
}

export interface TaskOrderItem {
  task_id: string
  position: number
}

const enc = encodeURIComponent

/** Persists a batch of manual task positions within a project. */
export async function reorderTasksInProject(projectId: string, items: TaskOrderItem[]): Promise<void> {
  if (!items.length) return
  await apiPut(`/v1/projects/${enc(projectId)}/tasks/order`, { items })
}

export interface UpdateTaskPayload {
  title?: string
  description?: string
  priority?: number
  assignee_principal_id?: string
  due_at?: string
  start_date?: string
  time_estimate_seconds?: number
  sprint_points?: number
  tags?: string[]
}

/** Partial update of a task's detail fields. */
export async function updateTaskInProject(
  projectId: string,
  taskId: string,
  payload: UpdateTaskPayload,
): Promise<Task> {
  const updated = await apiPatch<Task>(
    `/v1/projects/${enc(projectId)}/tasks/${enc(taskId)}`,
    payload,
  )
  applyTask(projectId, updated)
  return updated
}

export interface MoveTaskResult {
  task: Task
  moved: boolean
  transitionError?: string
}

/**
 * Walks the workflow graph from the task's current status to targetStatus and
 * applies each transition. Returns the partial result if a step fails.
 */
export async function moveTaskToStatus(
  projectId: string,
  task: Task,
  targetStatus: string,
): Promise<MoveTaskResult> {
  if (task.status === targetStatus) return { task, moved: false }
  const workflow = workflowCache[projectId]?.workflow ?? null
  const path = workflow
    ? findTransitionPath(workflow.definition.transitions ?? [], task.status, targetStatus)
    : [targetStatus]
  if (!path) {
    return {
      task,
      moved: false,
      transitionError: `No allowed transition path from "${statusLabel(task.status)}" to "${statusLabel(targetStatus)}".`,
    }
  }
  let current = task
  let moved = false
  let transitionError: string | undefined
  for (const next of path) {
    const body: Record<string, unknown> = { to_status: next }
    if (isLeaseActive(current) && current.lease_id) body['lease_id'] = current.lease_id
    try {
      const updated = await apiPost<Task>(
        `/v1/projects/${enc(projectId)}/tasks/${enc(current.id)}/transition`,
        body,
      )
      current = updated
      moved = true
      applyTask(projectId, updated)
    } catch (err) {
      transitionError = errorText(err, `Could not move to "${statusLabel(next)}"`)
      break
    }
  }
  return { task: current, moved, transitionError }
}

/** Finds the shortest directed path of allowed workflow transitions from -> to. */
function findTransitionPath(transitions: TransitionDef[], from: string, to: string): string[] | null {
  if (from === to) return []
  const queue: Array<{ status: string; path: string[] }> = [{ status: from, path: [] }]
  const seen = new Set<string>([from])
  while (queue.length) {
    const current = queue.shift()!
    for (const tr of transitions) {
      if (tr.from !== current.status || seen.has(tr.to)) continue
      const path = [...current.path, tr.to]
      if (tr.to === to) return path
      seen.add(tr.to)
      queue.push({ status: tr.to, path })
    }
  }
  return null
}

/**
 * Creates a task in the project's initial workflow state and, when a different
 * targetStatus is requested, walks the workflow's allowed transitions to reach
 * it. A failed step never hides the created task: the result reports where the
 * task ended up and why it stopped so the caller can surface a toast.
 */
export async function createTaskInProject(
  projectId: string,
  input: CreateTaskPayload,
  targetStatus?: string | null,
): Promise<CreateTaskResult> {
  const body: Record<string, unknown> = { title: input.title }
  if (input.description && input.description.trim()) body['description'] = input.description.trim()
  if (typeof input.priority === 'number' && input.priority !== 0) body['priority'] = input.priority
  if (input.parent_task_id) body['parent_task_id'] = input.parent_task_id
  if (input.assignee_principal_id) body['assignee_principal_id'] = input.assignee_principal_id
  if (input.due_at) body['due_at'] = input.due_at

  const created = await apiPost<Task>(`/v1/projects/${enc(projectId)}/tasks`, body)
  applyTask(projectId, created)
  let task = created
  let moved = false
  let transitionError: string | undefined

  if (targetStatus && targetStatus !== created.status) {
    const workflow = workflowCache[projectId]?.workflow ?? null
    let path: string[] | null
    if (workflow) {
      path = findTransitionPath(workflow.definition.transitions ?? [], created.status, targetStatus)
    } else {
      // Workflow definition not cached: attempt the direct move and let the server decide.
      path = [targetStatus]
    }
    if (!path) {
      transitionError = `No allowed transition path from "${statusLabel(created.status)}" to "${statusLabel(targetStatus)}".`
    } else {
      for (const next of path) {
        try {
          const updated = await apiPost<Task>(
            `/v1/projects/${enc(projectId)}/tasks/${enc(created.id)}/transition`,
            { to_status: next },
          )
          task = updated
          moved = true
          applyTask(projectId, updated)
        } catch (err) {
          transitionError = errorText(
            err,
            `Could not move from "${statusLabel(task.status)}" to "${statusLabel(next)}"`,
          )
          break
        }
      }
    }
  }
  return { task, moved, transitionError }
}
