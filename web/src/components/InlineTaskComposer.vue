<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import Spinner from './Spinner.vue'
import StatusIcon from './StatusIcon.vue'

const props = withDefaults(
  defineProps<{
    status?: string | null
    pending?: boolean
    error?: string
    placeholder?: string
    indent?: number
    submitLabel?: string
  }>(),
  {
    status: null,
    pending: false,
    error: '',
    placeholder: 'Task Name',
    indent: 0,
    submitLabel: 'Save',
  },
)

const emit = defineEmits<{
  (e: 'submit', title: string): void
  (e: 'cancel'): void
}>()

const title = ref('')
const input = ref<HTMLInputElement | null>(null)

function focusInput() {
  nextTick(() => input.value?.focus())
}

function submit() {
  if (props.pending) return
  if (!title.value.trim()) {
    input.value?.focus()
    return
  }
  emit('submit', title.value.trim())
}

function cancel() {
  if (props.pending) return
  emit('cancel')
}

onMounted(focusInput)
defineExpose({ focus: focusInput, clear: () => (title.value = '') })
</script>

<template>
  <div
    class="border-b border-ink-700/40 bg-ink-850/40 py-2 pr-3"
    :style="{ paddingLeft: (10 + indent * 24) + 'px' }"
  >
    <div class="flex flex-wrap items-center gap-2 rounded-xl border border-brand-500/45 bg-ink-800/85 px-2.5 py-1.5 shadow-[0_0_0_3px_rgba(123,104,238,0.08)]">
      <StatusIcon v-if="status" :status="status" :size="17" />
      <input
        ref="input"
        v-model="title"
        type="text"
        class="min-w-[160px] flex-1 border-0 bg-transparent px-0.5 py-0.5 text-[13px] text-mist-100 placeholder:text-mist-400/70 focus:outline-none"
        :placeholder="placeholder"
        maxlength="500"
        autocomplete="off"
        :disabled="pending"
        aria-label="New task title"
        @keydown.enter.prevent="submit"
        @keydown.esc.prevent="cancel"
      />
      <div class="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          class="btn btn-ghost btn-sm"
          :disabled="pending"
          @click="cancel"
        >
          Cancel
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="pending || !title.trim()"
          @click="submit"
        >
          <Spinner v-if="pending" :size="12" />
          {{ pending ? 'Saving…' : submitLabel }}
        </button>
      </div>
    </div>
    <p v-if="error" class="mt-1.5 text-[11px] text-red-300" role="alert">{{ error }}</p>
  </div>
</template>
