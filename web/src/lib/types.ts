export interface Organization {
  id: string
  name: string
  created_at: string
  updated_at: string
}

export interface Workspace {
  id: string
  org_id: string
  name: string
  created_at: string
  updated_at: string
}

export interface Project {
  id: string
  org_id: string
  workspace_id: string
  name: string
  description?: string | null
  created_at: string
  updated_at: string
}

export interface Principal {
  id: string
  org_id: string
  kind: string
  display_name: string
  email?: string | null
  role: string
  status: string
  created_at: string
  updated_at: string
}

export interface AgentParameters {
  provider: string
  model: string
  model_version?: string
  reasoning_mode?: string
  reasoning_effort?: string
  temperature?: number
  top_p?: number
  harness?: string
  harness_version?: string
  client_version?: string
  prompt_template_id?: string
  session_id?: string
  run_id?: string
  execution_mode?: string
  metadata?: Record<string, string>
}

export interface AgentProfile {
  id: string
  principal_id: string
  org_id: string
  provider: string
  model: string
  model_version?: string | null
  reasoning_mode?: string | null
  reasoning_effort?: string | null
  harness?: string | null
  harness_version?: string | null
  client_version?: string | null
  execution_mode?: string | null
  parameters_json?: string | null
  created_at: string
  updated_at: string
}

export interface ListPrincipalsResponse {
  principals: Principal[]
  agent_profiles: AgentProfile[]
}

export interface TokenScope {
  type: 'workspace' | 'project'
  id: string
  access: 'read' | 'write'
}

export interface TokenMetadata {
  id: string
  org_id: string
  principal_id: string
  token_hint: string
  label: string
  status: string
  expires_at?: string | null
  created_at: string
  last_used_at?: string | null
  revoked_at?: string | null
  scopes?: TokenScope[]
}

export interface IssuedToken {
  plain: string
  token: TokenMetadata
}

export interface SessionResponse {
  csrf_token: string
  principal: Principal
  agent_profile?: AgentProfile | null
  token: TokenMetadata
}

// Pagination metadata embedded in list responses.
export interface ListPage {
  limit: number
  offset: number
  truncated: boolean
  next_offset?: number | null
}

export interface StateDef {
  name: string
  wip_limit?: number | null
}

export interface TransitionDef {
  from: string
  to: string
}

export interface WorkflowDefinition {
  initial_state: string
  states: StateDef[]
  transitions: TransitionDef[]
}

export interface Workflow {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  name: string
  version: number
  definition: WorkflowDefinition
  created_at: string
  updated_at: string
}

export interface Task {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  workflow_id: string
  workflow_version: number
  title: string
  description?: string | null
  status: string
  priority: number
  position?: number
  start_date?: string | null
  time_estimate_seconds?: number
  sprint_points?: number
  tags?: string[]
  parent_task_id?: string | null
  assignee_principal_id?: string | null
  due_at?: string | null
  lease_id?: string | null
  lease_owner?: string | null
  lease_expires_at?: string | null
  attempts: number
  created_by: string
  created_at: string
  updated_at: string
}

export interface TaskActivity {
  id: string
  task_id?: string
  action: string
  actor_principal_id: string
  actor_kind: string
  metadata_json: string
  created_at: string
}

export interface TaskTag {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  name: string
  color: string
  created_at: string
  updated_at: string
}

export interface TaskComment {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  task_id: string
  author_principal_id: string
  author_kind: string
  body: string
  created_at: string
  updated_at: string
}

export interface Handoff {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  task_id: string
  lease_id: string
  author_principal_id: string
  outcome: string
  summary: string
  evidence: string[]
  created_at: string
}

export interface TimeEntry {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  task_id?: string | null
  actor_principal_id: string
  actor_kind: string
  source: string
  started_at: string
  ended_at?: string | null
  duration_seconds: number
  notes?: string | null
  created_at: string
  updated_at: string
}

export interface ProjectStats {
  project_id: string
  tasks_total: number
  tasks_by_status: Record<string, number>
  tasks_by_priority: Record<string, number>
  claimed_tasks: number
  stuck_lease_tasks: number
  tracked_seconds_human: number
  tracked_seconds_agent: number
  handoffs_total: number
  transitions_total: number
  avg_cycle_seconds: number
}

export interface MemoryManifestEntry {
  id: string
  key: string
  digest: string
  revision: number
  head_hash: string
  updated_at: string
}

export interface MemoryListResponse extends ListPage {
  memories: MemoryManifestEntry[]
}

export interface MemoryEntry {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  key: string
  content: string
  digest: string
  head_hash: string
  revision: number
  archived: boolean
  created_by: string
  updated_by: string
  created_at: string
  updated_at: string
}

export interface MemoryRevision {
  id: string
  memory_id: string
  org_id: string
  workspace_id: string
  project_id: string
  seq: number
  parent_hash: string
  hash: string
  content: string
  digest: string
  rationale: string
  author_principal_id: string
  author_kind: string
  forced: boolean
  links_json?: string | null
  created_at: string
}

export interface SearchHit {
  chunk_id: string
  memory_id: string
  memory_key: string
  revision_seq: number
  revision_hash: string
  chunk_index: number
  text: string
  snippet: string
  score: number
  lexical_rank?: number | null
  vector_rank?: number | null
}

export interface SearchResult {
  hits: SearchHit[]
  mode: string
  degraded: boolean
  warnings?: string[]
}

export interface IndexResult {
  memory_id: string
  memory_key: string
  revision_seq: number
  revision_hash: string
  chunks: unknown[]
  embedded: number
  failed: number
  degraded: boolean
}

export interface ConflictContender {
  source: string
  scope: string
  author: string
  consequence: string
}

export interface ConflictRecord {
  id: string
  org_id: string
  workspace_id?: string | null
  project_id?: string | null
  kind: string
  scope: string
  contenders: ConflictContender[]
  requester_principal_id: string
  requester_kind: string
  automated: boolean
  state: string
  policy_floor_applied: string
  resolution_actor_principal_id?: string | null
  resolution_reason?: string | null
  resolved_at?: string | null
  deadline?: string | null
  created_at: string
  updated_at: string
}

export interface ConfirmationRecord {
  id: string
  org_id: string
  workspace_id?: string | null
  project_id?: string | null
  action_type: string
  action_digest: string
  target_type: string
  target_id: string
  target_version: string
  requester_principal_id: string
  requester_kind: string
  execution_mode: string
  mode_source: string
  state: string
  requires_blocking: boolean
  approver_principal_id?: string | null
  decided_at?: string | null
  expires_at?: string | null
  review_state?: string | null
  review_actor_principal_id?: string | null
  review_notes?: string | null
  created_at: string
  updated_at: string
}

export interface Lesson {
  id: string
  org_id: string
  workspace_id?: string | null
  project_id?: string | null
  title: string
  rule: string
  condition: string
  scope: string
  status: string
  proposed_by: string
  evidence_json: string
  reviewed_by?: string | null
  review_note?: string | null
  expires_at?: string | null
  created_at: string
  updated_at: string
}

export interface LessonListResponse extends ListPage {
  lessons: Lesson[]
}

export interface AuditEvent {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  chain_id: string
  chain_seq: number
  actor_principal_id: string
  actor_kind: string
  action: string
  resource_type: string
  resource_id: string
  outcome: string
  request_id: string
  trace_id: string
  before_hash: string
  after_hash: string
  metadata_json: string
  previous_hash: string
  hash: string
  created_at: string
}

export interface OutboxEvent {
  id: string
  org_id: string
  workspace_id: string
  project_id: string
  sequence: number
  event_type: string
  entity_type: string
  entity_id: string
  payload_json: string
  created_at: string
}
