import { reactive } from 'vue'

export type ToastKind = 'success' | 'error' | 'info' | 'warning'

export interface ToastItem {
  id: number
  kind: ToastKind
  message: string
  detail?: string
}

const state = reactive<{ items: ToastItem[] }>({ items: [] })
let nextId = 1

export function toastState() {
  return state
}

export function dismissToast(id: number) {
  const idx = state.items.findIndex((t) => t.id === id)
  if (idx >= 0) state.items.splice(idx, 1)
}

export function pushToast(kind: ToastKind, message: string, detail?: string) {
  const id = nextId++
  state.items.push({ id, kind, message, detail })
  if (state.items.length > 5) state.items.shift()
  const ttl = kind === 'error' ? 9000 : 4500
  window.setTimeout(() => dismissToast(id), ttl)
  return id
}

export function toastSuccess(message: string, detail?: string) {
  return pushToast('success', message, detail)
}

export function toastError(message: string, detail?: string) {
  return pushToast('error', message, detail)
}

export function toastWarning(message: string, detail?: string) {
  return pushToast('warning', message, detail)
}

export function toastInfo(message: string, detail?: string) {
  return pushToast('info', message, detail)
}
