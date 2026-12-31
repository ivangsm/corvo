<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import Icon from './Icon.vue'
import Modal from './Modal.vue'
import Spinner from './Spinner.vue'
import { apiDelete, apiGet, apiPatch, apiPost, errorDetail, errorText } from '../lib/api'
import { setProjectTags } from '../lib/store'
import { toastError, toastSuccess } from '../lib/toast'
import type { TaskTag } from '../lib/types'

const props = defineProps<{
  open: boolean
  projectId: string | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'changed', tags: TaskTag[]): void
}>()

const enc = encodeURIComponent
const tags = ref<TaskTag[]>([])
const nameDrafts = reactive<Record<string, string>>({})
const loading = ref(false)
const error = ref('')
const rowPending = ref<string | null>(null)
const confirmDeleteId = ref<string | null>(null)
const newName = ref('')
const newColor = ref('#7b68ee')
const creating = ref(false)

function chipStyle(color: string): Record<string, string> {
  return {
    backgroundColor: color + '2e',
    color,
    boxShadow: `inset 0 0 0 1px ${color}66`,
  }
}

function syncDrafts(list: TaskTag[]) {
  for (const key of Object.keys(nameDrafts)) delete nameDrafts[key]
  for (const tag of list) nameDrafts[tag.id] = tag.name
}

async function load() {
  const projectId = props.projectId
  if (!projectId) return
  loading.value = true
  error.value = ''
  try {
    const res = await apiGet<{ tags?: TaskTag[] }>(`/v1/projects/${enc(projectId)}/tags`)
    const list = Array.isArray(res?.tags) ? res.tags : []
    tags.value = list
    syncDrafts(list)
    setProjectTags(projectId, list)
    emit('changed', list)
  } catch (err) {
    error.value = errorText(err, 'Could not load project tags')
  } finally {
    loading.value = false
  }
}

watch(
  () => [props.open, props.projectId] as const,
  ([open]) => {
    if (!open) {
      confirmDeleteId.value = null
      return
    }
    newName.value = ''
    newColor.value = '#7b68ee'
    error.value = ''
    rowPending.value = null
    void load()
  },
  { immediate: true },
)

async function createTag() {
  const projectId = props.projectId
  if (!projectId || creating.value) return
  const name = newName.value.trim()
  if (!name) {
    error.value = 'Tag name is required.'
    return
  }
  creating.value = true
  error.value = ''
  try {
    const created = await apiPost<TaskTag>(`/v1/projects/${enc(projectId)}/tags`, {
      name,
      color: newColor.value,
    })
    const next = [...tags.value, created].sort((a, b) => a.name.localeCompare(b.name))
    tags.value = next
    nameDrafts[created.id] = created.name
    newName.value = ''
    setProjectTags(projectId, next)
    emit('changed', next)
    toastSuccess('Tag created', created.name)
  } catch (err) {
    error.value = errorText(err, 'Could not create tag')
    toastError(error.value, errorDetail(err))
  } finally {
    creating.value = false
  }
}

async function updateTag(tag: TaskTag, patch: { name?: string; color?: string }) {
  const projectId = props.projectId
  if (!projectId || rowPending.value) return
  if (patch.name !== undefined && patch.name === tag.name) return
  if (patch.color !== undefined && patch.color === tag.color) return
  rowPending.value = tag.id
  error.value = ''
  try {
    const updated = await apiPatch<TaskTag>(`/v1/projects/${enc(projectId)}/tags/${enc(tag.id)}`, patch)
    const next = tags.value
      .map((t) => (t.id === updated.id ? updated : t))
      .sort((a, b) => a.name.localeCompare(b.name))
    tags.value = next
    nameDrafts[updated.id] = updated.name
    setProjectTags(projectId, next)
    emit('changed', next)
  } catch (err) {
    error.value = errorText(err, 'Could not update tag')
    toastError(error.value, errorDetail(err))
    nameDrafts[tag.id] = tag.name
  } finally {
    rowPending.value = null
  }
}

function submitRename(tag: TaskTag) {
  const draft = (nameDrafts[tag.id] ?? '').trim()
  if (!draft) {
    nameDrafts[tag.id] = tag.name
    return
  }
  if (draft === tag.name) return
  void updateTag(tag, { name: draft })
}

function changeColor(tag: TaskTag, event: Event) {
  const value = (event.target as HTMLInputElement).value
  void updateTag(tag, { color: value })
}

async function deleteTag(tag: TaskTag) {
  const projectId = props.projectId
  if (!projectId || rowPending.value) return
  rowPending.value = tag.id
  error.value = ''
  try {
    await apiDelete(`/v1/projects/${enc(projectId)}/tags/${enc(tag.id)}`)
    const next = tags.value.filter((t) => t.id !== tag.id)
    tags.value = next
    delete nameDrafts[tag.id]
    setProjectTags(projectId, next)
    emit('changed', next)
    confirmDeleteId.value = null
    toastSuccess('Tag deleted', tag.name)
  } catch (err) {
    error.value = errorText(err, 'Could not delete tag')
    toastError(error.value, errorDetail(err))
  } finally {
    rowPending.value = null
  }
}
</script>

<template>
  <Modal
    :open="open"
    title="Manage tags"
    subtitle="Recommended starter tags are preloaded with colors. Rename, recolor, add or remove tags for this project."
    max-width="max-w-xl"
    :closeable="rowPending === null && !creating"
    @close="emit('close')"
  >
    <div v-if="loading" class="flex items-center gap-2 py-6 text-xs text-mist-400">
      <Spinner :size="14" /> Loading tags…
    </div>
    <div v-else class="space-y-4">
      <p v-if="error" class="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-xs text-red-200" role="alert">
        {{ error }}
      </p>

      <div class="max-h-[46vh] overflow-y-auto rounded-lg border border-ink-700">
        <div
          v-for="tag in tags"
          :key="tag.id"
          class="flex flex-wrap items-center gap-2 border-b border-ink-700/60 px-3 py-2 last:border-b-0"
        >
          <span class="inline-flex min-w-[84px] max-w-[160px] shrink-0 items-center justify-center truncate rounded-full px-2 py-0.5 text-[11px] font-medium" :style="chipStyle(tag.color)">
            {{ nameDrafts[tag.id] || tag.name }}
          </span>
          <input
            v-model="nameDrafts[tag.id]"
            type="text"
            class="input input-sm min-w-[100px] flex-1"
            maxlength="50"
            :disabled="rowPending !== null"
            :aria-label="`Name for tag ${tag.name}`"
            @keydown.enter.prevent="($event.target as HTMLInputElement).blur()"
            @blur="submitRename(tag)"
          />
          <label class="relative inline-flex h-8 w-8 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-ink-600" :style="{ backgroundColor: tag.color }" :title="`Color ${tag.color}`">
            <input
              type="color"
              class="absolute inset-0 h-full w-full cursor-pointer opacity-0"
              :value="tag.color"
              :disabled="rowPending !== null"
              :aria-label="`Color for tag ${tag.name}`"
              @change="changeColor(tag, $event)"
            />
          </label>
          <template v-if="confirmDeleteId === tag.id">
            <button type="button" class="btn btn-danger btn-xs" :disabled="rowPending !== null" @click="deleteTag(tag)">
              <Spinner v-if="rowPending === tag.id" :size="11" />
              Remove
            </button>
            <button type="button" class="btn btn-ghost btn-xs" :disabled="rowPending !== null" @click="confirmDeleteId = null">
              Cancel
            </button>
          </template>
          <button
            v-else
            type="button"
            class="icon-btn h-8 w-8 shrink-0 hover:text-red-300"
            :disabled="rowPending !== null"
            :aria-label="`Delete tag ${tag.name}`"
            title="Delete tag"
            @click="confirmDeleteId = tag.id"
          >
            <Icon name="trash" :size="14" />
          </button>
          <p v-if="confirmDeleteId === tag.id" class="w-full text-[11px] text-amber-300/90">
            Removing “{{ tag.name }}” also removes it from every task in this project.
          </p>
        </div>
        <p v-if="tags.length === 0" class="px-3 py-6 text-center text-xs text-mist-400 italic">
          No tags in this project yet.
        </p>
      </div>

      <form class="flex flex-wrap items-end gap-2 rounded-lg border border-ink-700 bg-ink-900/50 p-3" @submit.prevent="createTag">
        <div class="min-w-[160px] flex-1">
          <label for="new-tag-name" class="label">New tag</label>
          <input
            id="new-tag-name"
            v-model="newName"
            type="text"
            class="input input-sm"
            placeholder="Tag name"
            maxlength="50"
            autocomplete="off"
            :disabled="creating"
          />
        </div>
        <div>
          <label for="new-tag-color" class="label">Color</label>
          <div class="relative h-8 w-12 overflow-hidden rounded-lg border border-ink-600" :style="{ backgroundColor: newColor }">
            <input
              id="new-tag-color"
              v-model="newColor"
              type="color"
              class="absolute inset-0 h-full w-full cursor-pointer opacity-0"
              :disabled="creating"
            />
          </div>
        </div>
        <button type="submit" class="btn btn-primary btn-sm" :disabled="creating || !newName.trim()">
          <Spinner v-if="creating" :size="12" />
          <Icon v-else name="plus" :size="13" />
          Add tag
        </button>
      </form>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" :disabled="rowPending !== null || creating" @click="emit('close')">
        Done
      </button>
    </template>
  </Modal>
</template>
