import { reactive } from 'vue'

export const ui = reactive({
  workspaceModal: false,
  projectModal: false,
  searchOpen: false,
  mobileNav: false,
})

export function openWorkspaceModal() {
  ui.workspaceModal = true
}

export function openProjectModal() {
  ui.projectModal = true
}

export function openSearch() {
  ui.searchOpen = true
  ui.mobileNav = false
}

export function closeAllModals() {
  ui.workspaceModal = false
  ui.projectModal = false
  ui.searchOpen = false
}
