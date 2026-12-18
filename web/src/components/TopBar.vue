<script setup lang="ts">
import { ref } from 'vue'
import Avatar from './Avatar.vue'
import Icon from './Icon.vue'
import { goBack, goForward, useRoute } from '../lib/router'
import {
  activeWorkspaceId,
  activeWorkspaceName,
  logout,
  me,
  selectWorkspace,
  workspaces,
} from '../lib/store'
import { goTo } from '../lib/nav'
import { openSearch, openWorkspaceModal, ui } from '../lib/ui'

const { canBack, canForward, route } = useRoute()
const wsMenuOpen = ref(false)
const userMenuOpen = ref(false)
</script>

<template>
  <header class="relative z-50 flex h-12 shrink-0 items-center gap-2 border-b border-ink-700/80 bg-ink-850 px-2.5 sm:px-3">
    <!-- Mobile nav toggle -->
    <button
      type="button"
      class="icon-btn md:hidden"
      aria-label="Open navigation"
      title="Navigation"
      @click="ui.mobileNav = true"
    >
      <Icon name="list" :size="18" />
    </button>

    <!-- App mark -->
    <div class="flex items-center gap-2 pr-1">
      <Icon name="logo" :size="26" />
      <span class="hidden text-sm font-bold tracking-tight text-mist-100 sm:inline">Corvo</span>
    </div>

    <!-- Workspace switcher -->
    <div class="relative">
      <button
        type="button"
        class="flex h-8 max-w-[190px] items-center gap-1.5 rounded-lg border border-ink-700 bg-ink-800/70 px-2 text-xs font-medium text-mist-200 transition-colors hover:border-ink-600 hover:bg-ink-750"
        aria-haspopup="menu"
        :aria-expanded="wsMenuOpen"
        aria-label="Switch workspace"
        title="Switch workspace"
        @click="wsMenuOpen = !wsMenuOpen"
      >
        <Icon name="building" :size="14" class="text-brand-400" />
        <span class="truncate">{{ activeWorkspaceName }}</span>
        <Icon name="chevronDown" :size="13" class="text-mist-400" />
      </button>
      <div v-if="wsMenuOpen" class="fixed inset-0 z-40" @click="wsMenuOpen = false"></div>
      <div
        v-if="wsMenuOpen"
        class="absolute top-full left-0 z-50 mt-1.5 w-64 rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_18px_50px_rgba(0,0,0,0.55)] animate-pop-in"
        role="menu"
        aria-label="Workspaces"
      >
        <p class="px-2 pt-1 pb-1.5 text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Workspaces</p>
        <p v-if="workspaces.length === 0" class="px-2 py-1.5 text-xs text-mist-400">No workspaces yet.</p>
        <button
          v-for="w in workspaces"
          :key="w.id"
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] transition-colors"
          :class="
            w.id === activeWorkspaceId
              ? 'bg-brand-500/15 text-mist-100'
              : 'text-mist-300 hover:bg-ink-750 hover:text-mist-100'
          "
          role="menuitem"
          @click="
            () => {
              selectWorkspace(w.id)
              wsMenuOpen = false
            }
          "
        >
          <span
            class="flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-[10px] font-bold text-white"
            :style="{ backgroundColor: w.id === activeWorkspaceId ? '#7b68ee' : '#3a4252' }"
          >
            {{ (w.name || 'W').slice(0, 1).toUpperCase() }}
          </span>
          <span class="min-w-0 flex-1 truncate">{{ w.name }}</span>
          <Icon v-if="w.id === activeWorkspaceId" name="check" :size="14" class="text-brand-400" />
        </button>
        <div class="my-1.5 border-t border-ink-700"></div>
        <button
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100"
          role="menuitem"
          @click="
            () => {
              wsMenuOpen = false
              openWorkspaceModal()
            }
          "
        >
          <Icon name="plus" :size="14" />
          New workspace
        </button>
      </div>
    </div>

    <div class="mx-0.5 hidden h-5 w-px bg-ink-700 sm:block"></div>

    <!-- Back / forward -->
    <div class="flex items-center gap-0.5">
      <button
        type="button"
        class="icon-btn h-7 w-7"
        :disabled="!canBack"
        aria-label="Go back"
        title="Back"
        @click="goBack"
      >
        <Icon name="arrowLeft" :size="16" />
      </button>
      <button
        type="button"
        class="icon-btn h-7 w-7"
        :disabled="!canForward"
        aria-label="Go forward"
        title="Forward"
        @click="goForward"
      >
        <Icon name="arrowRight" :size="16" />
      </button>
    </div>

    <!-- Global search -->
    <div class="flex min-w-0 flex-1 justify-center px-1 sm:px-3">
      <button
        type="button"
        class="flex h-8 w-full max-w-[560px] items-center gap-2 rounded-lg border border-ink-700 bg-ink-900/70 px-2.5 text-xs text-mist-400 transition-colors hover:border-ink-600 hover:bg-ink-800 hover:text-mist-300"
        aria-label="Open global search"
        @click="openSearch"
      >
        <Icon name="search" :size="15" class="shrink-0" />
        <span class="min-w-0 flex-1 truncate text-left">Search tasks, projects, memories…</span>
        <kbd
          class="hidden shrink-0 items-center rounded border border-ink-600 bg-ink-800 px-1.5 py-0.5 font-sans text-[10px] font-medium text-mist-400 sm:inline-flex"
          >⌘K</kbd
        >
      </button>
    </div>

    <!-- Shortcuts -->
    <nav class="flex items-center gap-0.5" aria-label="Quick actions">
      <div class="tooltip-wrap">
        <button
          type="button"
          class="icon-btn"
          :class="route.path === '/agents' ? 'bg-ink-700 text-mist-100' : ''"
          aria-label="Agents and tokens"
          @click="goTo('/agents')"
        >
          <Icon name="agent" :size="18" />
        </button>
        <span class="tooltip">Agents &amp; tokens</span>
      </div>
      <div class="tooltip-wrap hidden sm:block">
        <button
          type="button"
          class="icon-btn"
          :class="route.path === '/queues' ? 'bg-ink-700 text-mist-100' : ''"
          aria-label="Queues"
          @click="goTo('/queues')"
        >
          <Icon name="queues" :size="18" />
        </button>
        <span class="tooltip">Queues</span>
      </div>
      <div class="tooltip-wrap hidden sm:block">
        <button
          type="button"
          class="icon-btn"
          :class="route.path === '/audit' ? 'bg-ink-700 text-mist-100' : ''"
          aria-label="Audit"
          @click="goTo('/audit')"
        >
          <Icon name="audit" :size="18" />
        </button>
        <span class="tooltip">Audit</span>
      </div>
      <div class="tooltip-wrap">
        <button
          type="button"
          class="icon-btn"
          :class="route.path === '/settings' ? 'bg-ink-700 text-mist-100' : ''"
          aria-label="Settings"
          @click="goTo('/settings')"
        >
          <Icon name="settings" :size="18" />
        </button>
        <span class="tooltip">Settings</span>
      </div>
    </nav>

    <div class="mx-0.5 h-5 w-px bg-ink-700"></div>

    <!-- User menu -->
    <div class="relative">
      <button
        type="button"
        class="flex h-8 items-center gap-1.5 rounded-lg px-1.5 transition-colors hover:bg-ink-750"
        aria-haspopup="menu"
        :aria-expanded="userMenuOpen"
        aria-label="Account menu"
        @click="userMenuOpen = !userMenuOpen"
      >
        <Avatar
          :name="me?.principal.display_name"
          :seed="me?.principal.id"
          :size="26"
          :title="me?.principal.display_name"
        />
        <Icon name="chevronDown" :size="13" class="text-mist-400" />
      </button>
      <div v-if="userMenuOpen" class="fixed inset-0 z-40" @click="userMenuOpen = false"></div>
      <div
        v-if="userMenuOpen"
        class="absolute top-full right-0 z-50 mt-1.5 w-64 rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_18px_50px_rgba(0,0,0,0.55)] animate-pop-in"
        role="menu"
        aria-label="Account"
      >
        <div class="flex items-center gap-2.5 px-2 py-2">
          <Avatar :name="me?.principal.display_name" :seed="me?.principal.id" :size="34" />
          <div class="min-w-0">
            <p class="truncate text-[13px] font-semibold text-mist-100">{{ me?.principal.display_name }}</p>
            <p class="truncate text-[11px] text-mist-400">
              {{ me?.principal.email || me?.principal.role || 'Member' }}
            </p>
          </div>
        </div>
        <div class="my-1 border-t border-ink-700"></div>
        <button
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100"
          role="menuitem"
          @click="
            () => {
              userMenuOpen = false
              goTo('/settings')
            }
          "
        >
          <Icon name="settings" :size="15" /> Settings
        </button>
        <button
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100"
          role="menuitem"
          @click="
            () => {
              userMenuOpen = false
              goTo('/agents')
            }
          "
        >
          <Icon name="key" :size="15" /> Agents &amp; tokens
        </button>
        <div class="my-1 border-t border-ink-700"></div>
        <button
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] text-red-300 transition-colors hover:bg-red-500/10 hover:text-red-200"
          role="menuitem"
          @click="
            () => {
              userMenuOpen = false
              logout()
            }
          "
        >
          <Icon name="logout" :size="15" /> Log out
        </button>
      </div>
    </div>
  </header>
</template>
