<script setup lang="ts">
import { nextTick, onMounted, ref, watch } from 'vue'
import Icon from '../components/Icon.vue'
import Spinner from '../components/Spinner.vue'
import { loginError, loginPending, sessionNotice, signIn } from '../lib/store'

const tokenInput = ref('')
const showToken = ref(false)
const inputRef = ref<HTMLInputElement | null>(null)

async function submit() {
  if (loginPending.value) return
  const ok = await signIn(tokenInput.value)
  if (ok) tokenInput.value = ''
  else nextTick(() => inputRef.value?.focus())
}

watch(sessionNotice, (msg) => {
  if (msg) nextTick(() => inputRef.value?.focus())
})

onMounted(() => {
  nextTick(() => inputRef.value?.focus())
})
</script>

<template>
  <div
    class="relative flex min-h-full items-center justify-center overflow-y-auto bg-ink-950 px-4 py-10"
    style="
      background-image:
        radial-gradient(900px 480px at 50% -10%, rgba(123, 104, 238, 0.22), transparent 65%),
        radial-gradient(700px 380px at 100% 110%, rgba(15, 155, 142, 0.1), transparent 60%);
    "
  >
    <div class="w-full max-w-[430px] animate-pop-in">
      <div class="mb-6 flex flex-col items-center text-center">
        <Icon name="logo" :size="52" />
        <h1 class="mt-3 text-[22px] font-bold tracking-tight text-mist-100">Sign in to Corvo</h1>
        <p class="mt-1 text-[13px] text-mist-400">Use your Corvo API token to open the workspace.</p>
      </div>

      <div class="rounded-2xl border border-ink-700 bg-ink-800/90 p-6 shadow-[0_30px_90px_rgba(0,0,0,0.55)] backdrop-blur">
        <div
          v-if="sessionNotice"
          class="mb-4 flex items-start gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2.5 text-xs text-amber-200"
          role="status"
        >
          <Icon name="info" :size="15" class="mt-0.5 shrink-0" />
          <span>{{ sessionNotice }}</span>
        </div>

        <form class="space-y-4" @submit.prevent="submit" novalidate>
          <div>
            <label for="login-token" class="label">API token</label>
            <div class="relative">
              <span class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-mist-400">
                <Icon name="key" :size="16" />
              </span>
              <input
                id="login-token"
                ref="inputRef"
                v-model="tokenInput"
                :type="showToken ? 'text' : 'password'"
                class="input py-2.5 pr-11 pl-9 font-mono text-[13px]"
                placeholder="corvo_…"
                autocomplete="off"
                autocapitalize="off"
                spellcheck="false"
                aria-describedby="login-token-hint"
                :disabled="loginPending"
              />
              <button
                type="button"
                class="absolute top-1/2 right-1.5 inline-flex h-8 w-8 -translate-y-1/2 items-center justify-center rounded-lg text-mist-400 transition-colors hover:bg-ink-700 hover:text-mist-100"
                :aria-label="showToken ? 'Hide token' : 'Show token'"
                :title="showToken ? 'Hide token' : 'Show token'"
                :aria-pressed="showToken"
                @click="showToken = !showToken"
              >
                <Icon :name="showToken ? 'eyeOff' : 'eye'" :size="17" />
              </button>
            </div>
            <p id="login-token-hint" class="mt-1.5 text-[11px] text-mist-400">
              Your token is exchanged for an HttpOnly session cookie on this Corvo server and is never stored in browser storage.
            </p>
          </div>

          <div
            v-if="loginError"
            class="flex items-start gap-2 rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2.5 text-xs text-red-200"
            role="alert"
          >
            <Icon name="alertTriangle" :size="15" class="mt-0.5 shrink-0" />
            <span class="break-words">{{ loginError }}</span>
          </div>

          <button type="submit" class="btn btn-primary w-full py-2.5 text-sm" :disabled="loginPending">
            <Spinner v-if="loginPending" :size="15" />
            {{ loginPending ? 'Signing in…' : 'Sign in' }}
          </button>
        </form>
      </div>

      <p class="mt-5 text-center text-[11px] text-mist-400/80">
        Corvo · Work orchestration, memory and audit for human + agent teams
      </p>
    </div>
  </div>
</template>
