<script setup lang="ts">
import { computed, onMounted } from 'vue'
import AddTaskModal from './components/AddTaskModal.vue'
import CreateProjectModal from './components/CreateProjectModal.vue'
import CreateWorkspaceModal from './components/CreateWorkspaceModal.vue'
import GlobalSearch from './components/GlobalSearch.vue'
import Icon from './components/Icon.vue'
import IconRail from './components/IconRail.vue'
import Sidebar from './components/Sidebar.vue'
import Spinner from './components/Spinner.vue'
import Toasts from './components/Toasts.vue'
import TopBar from './components/TopBar.vue'
import AgentsView from './views/AgentsView.vue'
import AuditView from './views/AuditView.vue'
import DashboardView from './views/DashboardView.vue'
import LoginView from './views/LoginView.vue'
import MemoryView from './views/MemoryView.vue'
import ProjectView from './views/ProjectView.vue'
import QueuesView from './views/QueuesView.vue'
import SettingsView from './views/SettingsView.vue'
import { useRoute } from './lib/router'
import { bootstrap, me, sessionState } from './lib/store'
import { ui } from './lib/ui'

const { route } = useRoute()

const currentView = computed(() => {
  switch (route.path) {
    case '/tasks':
      return ProjectView
    case '/memory':
      return MemoryView
    case '/agents':
      return AgentsView
    case '/queues':
      return QueuesView
    case '/audit':
      return AuditView
    case '/settings':
      return SettingsView
    case '/home':
      return DashboardView
    default:
      return DashboardView
  }
})

const showLogin = computed(() => sessionState.value === 'guest')

onMounted(() => {
  // bootstrap() is idempotent; main.ts starts it immediately, this covers HMR remounts.
  if (sessionState.value === 'loading' && !me.value) void bootstrap()
})
</script>

<template>
  <div class="h-full">
    <!-- Boot splash -->
    <div
      v-if="sessionState === 'loading' && !me"
      class="flex h-full flex-col items-center justify-center gap-4 bg-ink-950 text-mist-300"
      role="status"
      aria-live="polite"
    >
      <Icon name="logo" :size="48" />
      <div class="flex items-center gap-2 text-sm">
        <Spinner :size="16" class="text-brand-400" />
        Loading Corvo…
      </div>
    </div>

    <!-- Login -->
    <LoginView v-else-if="showLogin" />

    <!-- Authenticated shell -->
    <div v-else class="flex h-full flex-col overflow-hidden bg-ink-950">
      <TopBar />
      <div class="flex min-h-0 flex-1">
        <IconRail class="hidden md:flex" />
        <div class="hidden md:flex md:min-h-0">
          <Sidebar />
        </div>
        <main class="relative min-w-0 flex-1 overflow-hidden bg-ink-900" aria-live="off">
          <component :is="currentView" :key="route.path" />
        </main>
      </div>

      <!-- Mobile navigation drawer -->
      <div v-if="ui.mobileNav" class="fixed inset-0 z-[70] md:hidden" role="dialog" aria-modal="true" aria-label="Navigation">
        <div class="absolute inset-0 bg-black/60" @click="ui.mobileNav = false"></div>
        <div class="absolute inset-y-0 left-0 flex animate-drawer-in">
          <Sidebar @navigate="ui.mobileNav = false" />
        </div>
      </div>

      <GlobalSearch />
      <AddTaskModal />
      <CreateWorkspaceModal />
      <CreateProjectModal />
      <Toasts />
    </div>
  </div>
</template>
