<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import Icon from './Icon.vue'
import Modal from './Modal.vue'
import Spinner from './Spinner.vue'
import { errorDetail, errorText } from '../lib/api'
import { navigate, useRoute } from '../lib/router'
import { activeWorkspaceId, createProject, workspaces } from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import { ui } from '../lib/ui'

const { route } = useRoute()

const workspaceId = ref('')
const name = ref('')
const description = ref('')
const error = ref('')
const pending = ref(false)
const inputRef = ref<HTMLInputElement | null>(null)

const canSubmit = computed(() => !!workspaceId.value && !!name.value.trim() && !pending.value)

watch(
  () => ui.projectModal,
  (open) => {
    if (open) {
      workspaceId.value =
        activeWorkspaceId.value && workspaces.value.some((w) => w.id === activeWorkspaceId.value)
          ? activeWorkspaceId.value
          : (workspaces.value[0]?.id ?? activeWorkspaceId.value ?? '')
      name.value = ''
      description.value = ''
      error.value = ''
      pending.value = false
      nextTick(() => inputRef.value?.focus())
    }
  },
)

function close() {
  if (pending.value) return
  ui.projectModal = false
}

async function submit() {
  if (pending.value) return
  if (!workspaceId.value) {
    error.value = 'Select a workspace for this project.'
    return
  }
  if (!name.value.trim()) {
    error.value = 'Project name is required.'
    return
  }
  pending.value = true
  error.value = ''
  try {
    const result = await createProject({
      workspaceId: workspaceId.value,
      name: name.value.trim(),
      description: description.value,
    })
    ui.projectModal = false
    if (result.workflowCreated) {
      toastSuccess('Project created', 'Default workflow ready: Todo → In Progress → In Review → Done')
    }
    if (route.path !== '/tasks') {
      navigate('/tasks', { project: result.project.id })
    }
  } catch (err) {
    error.value = errorText(err, 'Could not create project')
    toastError(error.value, errorDetail(err))
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <Modal
    :open="ui.projectModal"
    title="New project"
    subtitle="A default workflow (Todo → In Progress → In Review → Done) is created automatically."
    max-width="max-w-lg"
    :closeable="!pending"
    @close="close"
  >
    <form id="create-project-form" class="space-y-4" @submit.prevent="submit">
      <div v-if="workspaces.length === 0">
        <p class="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
          No workspace is available yet. Create a workspace first, then add this project.
        </p>
        <button
          type="button"
          class="btn btn-secondary btn-sm mt-2"
          @click="
            () => {
              ui.projectModal = false
              ui.workspaceModal = true
            }
          "
        >
          <Icon name="plus" :size="13" /> New workspace
        </button>
      </div>
      <div v-else>
        <label for="new-project-workspace" class="label">Workspace</label>
        <select id="new-project-workspace" v-model="workspaceId" class="input" :disabled="pending">
          <option v-for="w in workspaces" :key="w.id" :value="w.id">{{ w.name }}</option>
        </select>
      </div>
      <div>
        <label for="new-project-name" class="label">Project name</label>
        <input
          id="new-project-name"
          ref="inputRef"
          v-model="name"
          type="text"
          class="input"
          placeholder="e.g. Mobile App Rewrite"
          maxlength="160"
          autocomplete="off"
          :disabled="pending"
        />
      </div>
      <div>
        <label for="new-project-description" class="label">Description <span class="normal-case opacity-60">(optional)</span></label>
        <textarea
          id="new-project-description"
          v-model="description"
          class="input min-h-[76px] resize-y"
          placeholder="What is this project about?"
          rows="3"
          :disabled="pending"
        ></textarea>
      </div>
      <p v-if="error" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
        {{ error }}
      </p>
    </form>
    <template #footer>
      <button type="button" class="btn btn-ghost" :disabled="pending" @click="close">Cancel</button>
      <button type="submit" form="create-project-form" class="btn btn-primary" :disabled="!canSubmit">
        <Spinner v-if="pending" :size="14" />
        {{ pending ? 'Creating…' : 'Create project' }}
      </button>
    </template>
  </Modal>
</template>
