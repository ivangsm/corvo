import { apiPost, errorText } from './api'
import { statusLabel } from './format'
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

const enc = encodeURIComponent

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
