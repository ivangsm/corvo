<script setup lang="ts">
import { computed } from 'vue'
import { activeProjectId, projects, selectProject, workspaces } from '../lib/store'
import { shortId } from '../lib/format'

const props = withDefaults(
  defineProps<{
    allowEmpty?: boolean
    emptyLabel?: string
    ariaLabel?: string
    placeholder?: string
  }>(),
  { allowEmpty: false, emptyLabel: 'All projects', ariaLabel: 'Select project', placeholder: 'Select a project…' },
)

const workspaceName = (id: string) => {
  const ws = workspaces.value.find((w) => w.id === id)
  return ws ? ws.name : 'Workspace ' + shortId(id)
}

const groups = computed(() => {
  const map = new Map<string, typeof projects.value>()
  for (const p of projects.value) {
    const list = map.get(p.workspace_id) ?? []
    list.push(p)
    map.set(p.workspace_id, list)
  }
  // Ensure workspaces without projects still appear (with no options is fine)
  const out: Array<{ id: string; name: string; projects: typeof projects.value }> = []
  for (const ws of workspaces.value) {
    const list = map.get(ws.id)
    if (list && list.length) {
      out.push({ id: ws.id, name: ws.name, projects: list })
      map.delete(ws.id)
    }
  }
  for (const [id, list] of map.entries()) out.push({ id, name: workspaceName(id), projects: list })
  return out
})

function onChange(e: Event) {
  const value = (e.target as HTMLSelectElement).value
  selectProject(value)
}
</script>

<template>
  <select
    class="select-sm min-w-[180px] max-w-[280px] truncate"
    :value="activeProjectId"
    :aria-label="props.ariaLabel"
    @change="onChange"
  >
    <option v-if="props.allowEmpty" value="">{{ props.emptyLabel }}</option>
    <option v-else-if="!activeProjectId" value="" disabled>{{ props.placeholder }}</option>
    <optgroup v-for="g in groups" :key="g.id" :label="g.name">
      <option v-for="p in g.projects" :key="p.id" :value="p.id">{{ p.name }}</option>
    </optgroup>
  </select>
</template>
