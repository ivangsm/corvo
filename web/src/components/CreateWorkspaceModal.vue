<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import Modal from './Modal.vue'
import Spinner from './Spinner.vue'
import { errorDetail, errorText } from '../lib/api'
import { createWorkspace, selectWorkspace } from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import { ui } from '../lib/ui'

const name = ref('')
const error = ref('')
const pending = ref(false)
const inputRef = ref<HTMLInputElement | null>(null)

watch(
  () => ui.workspaceModal,
  (open) => {
    if (open) {
      name.value = ''
      error.value = ''
      pending.value = false
      nextTick(() => inputRef.value?.focus())
    }
  },
)

function close() {
  if (pending.value) return
  ui.workspaceModal = false
}

async function submit() {
  if (pending.value) return
  const value = name.value.trim()
  if (!value) {
    error.value = 'Workspace name is required.'
    return
  }
  pending.value = true
  error.value = ''
  try {
    const ws = await createWorkspace(value)
    selectWorkspace(ws.id)
    ui.workspaceModal = false
    toastSuccess('Workspace created', ws.name)
  } catch (err) {
    error.value = errorText(err, 'Could not create workspace')
    toastError(error.value, errorDetail(err))
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <Modal
    :open="ui.workspaceModal"
    title="New workspace"
    subtitle="Workspaces group projects, members and agents."
    max-width="max-w-md"
    :closeable="!pending"
    @close="close"
  >
    <form id="create-workspace-form" class="space-y-4" @submit.prevent="submit">
      <div>
        <label for="new-workspace-name" class="label">Workspace name</label>
        <input
          id="new-workspace-name"
          ref="inputRef"
          v-model="name"
          type="text"
          class="input"
          placeholder="e.g. Product Engineering"
          maxlength="120"
          autocomplete="off"
          :disabled="pending"
        />
      </div>
      <p v-if="error" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
        {{ error }}
      </p>
    </form>
    <template #footer>
      <button type="button" class="btn btn-ghost" :disabled="pending" @click="close">Cancel</button>
      <button type="submit" form="create-workspace-form" class="btn btn-primary" :disabled="pending">
        <Spinner v-if="pending" :size="14" />
        {{ pending ? 'Creating…' : 'Create workspace' }}
      </button>
    </template>
  </Modal>
</template>
