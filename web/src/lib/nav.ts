import { navigate } from './router'
import { activeProjectId } from './store'

export function goTo(path: string) {
  navigate(path, { project: activeProjectId.value || undefined })
}
