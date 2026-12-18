<script setup lang="ts">
import { computed, ref } from 'vue'
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'
import { navigate, useRoute } from '../lib/router'
import {
  activeProjectId,
  activeWorkspaceId,
  activeWorkspaceName,
  projectsError,
  projectCount,
  refreshDirectory,
  selectProject,
  selectWorkspace,
  tasksCache,
  workspaces,
  workspacesError,
  workspaceProjects,
} from '../lib/store'
import { projectColor } from '../lib/format'
import { openProjectModal, openWorkspaceModal } from '../lib/ui'

const emit = defineEmits<{ (e: 'navigate'): void }>()
const { route } = useRoute()

const wsMenuOpen = ref(false)
const treeCollapsed = ref(false)

const canCreateProject = computed(() => workspaces.value.length > 0 || !!activeWorkspaceId.value)

const hasDirectoryError = computed(() => !!(workspacesError.value || projectsError.value))
const directoryError = computed(() => workspacesError.value || projectsError.value)

const allTasksCount = computed(() => {
  const list = workspaceProjects.value
  if (!list.length) return null
  let total = 0
  for (const p of list) {
    const c = projectCount(p.id)
    if (c === null) return null
    total += c
  }
  return total
})

const allTasksActive = computed(() => route.path === '/tasks' && !route.query.project)

function isProjectLoading(id: string): boolean {
  const c = tasksCache[id]
  return !c || (c.loading && c.status === 'idle')
}

function isProjectError(id: string): boolean {
  const c = tasksCache[id]
  return !!c && c.status === 'error' && c.tasks.length === 0
}

function onAllTasks() {
  // Navigating without a project query clears the active scope via the route watcher.
  navigate('/tasks')
  emit('navigate')
}

function openProject(id: string) {
  if (route.path === '/tasks') {
    selectProject(id)
  } else {
    navigate('/tasks', { project: id })
  }
  emit('navigate')
}

function onSelectWorkspace(id: string) {
  selectWorkspace(id)
  wsMenuOpen.value = false
}

function onNewWorkspace() {
  wsMenuOpen.value = false
  openWorkspaceModal()
}

function onNewProject() {
  openProjectModal()
  emit('navigate')
}

function retry() {
  void refreshDirectory()
}

defineExpose({ closeMenus: () => (wsMenuOpen.value = false) })
</script>

<template>
  <aside
    class="flex h-full w-[252px] shrink-0 flex-col border-r border-ink-700/70 bg-ink-850"
    aria-label="Workspace navigation"
  >
    <!-- Workspace selector -->
    <div class="relative border-b border-ink-700/70 p-2.5">
      <button
        type="button"
        class="flex w-full items-center gap-2.5 rounded-lg border border-ink-700 bg-ink-800/70 px-2.5 py-2 text-left transition-colors hover:border-ink-600 hover:bg-ink-750"
        aria-haspopup="menu"
        :aria-expanded="wsMenuOpen"
        aria-label="Switch workspace"
        @click="wsMenuOpen = !wsMenuOpen"
      >
        <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-brand-500/90 text-xs font-bold text-white">
          {{ activeWorkspaceName.slice(0, 1).toUpperCase() }}
        </span>
        <span class="min-w-0 flex-1">
          <span class="block text-[10px] font-semibold tracking-wider text-mist-400 uppercase">Workspace</span>
          <span class="block truncate text-[13px] font-semibold text-mist-100">{{ activeWorkspaceName }}</span>
        </span>
        <Icon name="chevronDown" :size="15" class="text-mist-400" />
      </button>
      <div v-if="wsMenuOpen" class="fixed inset-0 z-40" @click="wsMenuOpen = false"></div>
      <div
        v-if="wsMenuOpen"
        class="absolute top-full right-2.5 left-2.5 z-50 mt-1 rounded-xl border border-ink-600 bg-ink-800 p-1.5 shadow-[0_18px_50px_rgba(0,0,0,0.55)] animate-pop-in"
        role="menu"
        aria-label="Workspaces"
      >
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
          @click="onSelectWorkspace(w.id)"
        >
          <span class="min-w-0 flex-1 truncate">{{ w.name }}</span>
          <Icon v-if="w.id === activeWorkspaceId" name="check" :size="14" class="text-brand-400" />
        </button>
        <div class="my-1.5 border-t border-ink-700"></div>
        <button
          type="button"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100"
          role="menuitem"
          @click="onNewWorkspace"
        >
          <Icon name="plus" :size="14" /> New workspace
        </button>
      </div>
    </div>

    <div class="min-h-0 flex-1 overflow-y-auto px-2 py-2.5">
      <!-- All Tasks -->
      <button
        type="button"
        class="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] font-medium transition-colors"
        :class="
          allTasksActive
            ? 'bg-[#27224a] text-mist-100 ring-1 ring-brand-500/35'
            : 'text-mist-300 hover:bg-ink-750 hover:text-mist-100'
        "
        :aria-current="allTasksActive ? 'page' : undefined"
        :title="`All Tasks - ${activeWorkspaceName}`"
        @click="onAllTasks"
      >
        <Icon name="layers" :size="16" :class="allTasksActive ? 'text-brand-400' : 'text-mist-400'" />
        <span class="min-w-0 flex-1 truncate">All Tasks - {{ activeWorkspaceName }}</span>
        <span
          v-if="allTasksCount !== null"
          class="rounded-md bg-ink-700/70 px-1.5 py-0.5 text-[11px] font-medium text-mist-300 tabular-nums"
          >{{ allTasksCount }}</span
        >
      </button>

      <!-- Projects header -->
      <div class="mt-4 mb-1 flex items-center justify-between px-2">
        <button
          type="button"
          class="flex items-center gap-1 text-[11px] font-semibold tracking-wider text-mist-400 uppercase transition-colors hover:text-mist-200"
          :aria-expanded="!treeCollapsed"
          aria-label="Toggle project tree"
          title="Collapse / expand projects"
          @click="treeCollapsed = !treeCollapsed"
        >
          <Icon :name="treeCollapsed ? 'chevronRight' : 'chevronDown'" :size="13" />
          Projects
          <span v-if="workspaceProjects.length" class="ml-0.5 rounded bg-ink-700/70 px-1 text-[10px] font-medium text-mist-300 tabular-nums">
            {{ workspaceProjects.length }}
          </span>
        </button>
        <div class="flex items-center gap-0.5">
          <button
            type="button"
            class="inline-flex h-6 w-6 items-center justify-center rounded-md text-mist-400 transition-colors hover:bg-ink-750 hover:text-mist-100"
            aria-label="New project"
            title="New project"
            @click="onNewProject"
          >
            <Icon name="plus" :size="14" />
          </button>
        </div>
      </div>

      <div v-if="hasDirectoryError" class="mb-2 rounded-lg border border-amber-500/25 bg-amber-500/10 px-2.5 py-2 text-[11px] leading-snug text-amber-200">
        <div class="flex items-start gap-1.5">
          <Icon name="alertTriangle" :size="13" class="mt-0.5 shrink-0" />
          <span class="min-w-0 flex-1 break-words">{{ directoryError }}</span>
          <button type="button" class="shrink-0 text-amber-100 underline hover:text-white" @click="retry">Retry</button>
        </div>
      </div>

      <template v-if="!treeCollapsed">
        <div v-if="workspaceProjects.length === 0" class="mt-1 rounded-xl border border-dashed border-ink-600/80 px-3 py-5 text-center">
          <span class="mx-auto mb-2 flex h-9 w-9 items-center justify-center rounded-lg border border-ink-700 bg-ink-800 text-mist-400">
            <Icon name="folder" :size="17" />
          </span>
          <p class="text-xs font-medium text-mist-200">No projects yet</p>
          <p class="mt-1 text-[11px] leading-relaxed text-mist-400">
            Create a project in this workspace to start tracking tasks.
          </p>
          <button
            type="button"
            class="btn btn-secondary btn-sm mt-3 w-full"
            :disabled="!canCreateProject"
            :title="canCreateProject ? 'Create a project' : 'Create a workspace first'"
            @click="onNewProject"
          >
            <Icon name="plus" :size="13" /> New Project
          </button>
        </div>

        <ul v-else class="space-y-0.5" role="tree" aria-label="Projects">
          <li v-for="p in workspaceProjects" :key="p.id" role="none">
            <button
              type="button"
              class="group flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] transition-colors"
              :class="
                p.id === activeProjectId && route.path === '/tasks'
                  ? 'bg-[#27224a] font-medium text-mist-100 ring-1 ring-brand-500/35'
                  : p.id === activeProjectId
                    ? 'bg-ink-750/70 text-mist-100'
                    : 'text-mist-300 hover:bg-ink-750 hover:text-mist-100'
              "
              role="treeitem"
              :aria-selected="p.id === activeProjectId"
              :title="p.name"
              @click="openProject(p.id)"
            >
              <span
                class="flex h-5 w-5 shrink-0 items-center justify-center rounded-md text-[10px] font-bold text-white shadow-sm"
                :style="{ backgroundColor: projectColor(p.id) }"
                aria-hidden="true"
              >
                {{ (p.name || 'P').slice(0, 1).toUpperCase() }}
              </span>
              <span class="min-w-0 flex-1 truncate">{{ p.name }}</span>
              <Spinner v-if="isProjectLoading(p.id)" :size="11" class="text-mist-400" />
              <span
                v-else-if="isProjectError(p.id)"
                class="text-[11px] font-semibold text-red-400"
                title="Could not load task count"
                >!</span
              >
              <span
                v-else
                class="rounded-md px-1.5 py-0.5 text-[11px] font-medium tabular-nums"
                :class="p.id === activeProjectId ? 'bg-brand-500/20 text-mist-100' : 'bg-ink-700/60 text-mist-400'"
                >{{ projectCount(p.id) ?? 0 }}</span
              >
            </button>
          </li>
        </ul>
      </template>

      <!-- Other workspace summary when tree collapsed -->
      <div v-if="treeCollapsed && workspaceProjects.length" class="px-2 pt-1 text-[11px] text-mist-400">
        {{ workspaceProjects.length }} project{{ workspaceProjects.length === 1 ? '' : 's' }} hidden
      </div>
    </div>

    <!-- Footer actions -->
    <div class="space-y-1.5 border-t border-ink-700/70 p-2.5">
      <button
        type="button"
        class="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100"
        @click="openWorkspaceModal"
      >
        <Icon name="building" :size="14" /> New Workspace
      </button>
      <button
        type="button"
        class="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-mist-300 transition-colors hover:bg-ink-750 hover:text-mist-100 disabled:cursor-not-allowed disabled:opacity-40"
        :disabled="!canCreateProject"
        :title="canCreateProject ? 'Create a project' : 'Create a workspace first'"
        @click="onNewProject"
      >
        <Icon name="folder" :size="14" /> New Project
      </button>
    </div>
  </aside>
</template>
