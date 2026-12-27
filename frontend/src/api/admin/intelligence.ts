import { apiClient } from '../client'

export type IntelligenceProbeOutcome = 'pass' | 'wrong' | 'error'
export type IntelligenceProbeState = 'observing' | 'stable' | 'fluctuating' | 'risky' | 'request_error'

export interface IntelligenceProbePoint {
  id: number
  outcome: IntelligenceProbeOutcome
  error_kind?: string
  error_message?: string
  first_token_ms: number | null
  duration_ms: number
  created_at: string
}

export interface IntelligenceProbeSummary {
  total: number
  passed: number
  recent_rate: number
  day_total: number
  day_passed: number
  day_rate: number
  effective_rate: number
  state: IntelligenceProbeState
  score: number | null
  avg_first_token_ms: number
  p95_duration_ms: number
  slowest_avg_ms: number
  cache_rate_24h: number | null
  cache_requests_24h: number
  latest_question: string
  runs: IntelligenceProbePoint[]
  // latest_detection 是最近一次推理检测（答对 X/question_count）；无记录时为 null。
  latest_detection?: IntelligenceDetection | null
}

export interface IntelligenceDetection {
  id: number
  target_id: number
  group_id: number
  model?: string
  kind: 'reasoning' | 'animation'
  seed: number
  question_count: number
  correct_count: number
  wrong_count: number
  error_count: number
  duration_ms: number
  created_at: string
  completed_at?: string | null
}

export interface IntelligenceProbeRunDetail {
  id: number
  target_id: number
  kind: 'reasoning' | 'animation'
  question_id: string
  question_prompt: string
  outcome: IntelligenceProbeOutcome
  error_kind: string
  error_message: string
  expected_answer: string
  answer_text: string
  raw_response: string
  first_token_ms: number | null
  duration_ms: number
  detection_id?: number
  created_at: string
}

export interface IntelligenceProbeTarget {
  id: number
  group_id: number
  group_name: string
  group_platform: string
  model: string
  enabled: boolean
  interval_seconds: number
  animation_enabled: boolean
  animation_interval_seconds: number
  audit_enabled: boolean
  audit_interval_seconds: number
  audit_sections: string[]
  audit_protocol: string
  audit_timeout_seconds: number
  baseline_iq_score: number | null
  last_probe_at: string | null
  last_animation_at: string | null
  last_audit_at: string | null
  next_probe_at?: string
  next_animation_at?: string
  next_audit_at?: string
  created_at?: string
  updated_at?: string
}

export interface IntelligenceArtifactMeta {
  id: number
  run_id: number
  created_at: string
  outcome: IntelligenceProbeOutcome
  has_svg: boolean
  has_animation: boolean
}

export interface IntelligenceAuditProbe {
  id: string
  name: string
  status: string
  ms?: number
  error?: string
}

export interface IntelligenceAuditResult {
  id: number
  target_id: number
  group_id: number
  model: string
  audit_id: string
  status: string
  iq_score: number | null
  iq_complete: boolean
  fingerprint_top_model: string
  fingerprint_state: 'unknown' | 'match' | 'mismatch' | 'inconclusive'
  fingerprint_prob: number | null
  total_score: number | null
  integrity_score: number | null
  integrity_coverage: number | null
  scoring_version: string
  decision_status: string
  decision_reason: string
  error_message: string
  probes: IntelligenceAuditProbe[]
  created_at: string
}

export interface IntelligenceAuditJob {
  id: number
  target_id: number
  group_id: number
  model: string
  service_url: string
  audit_id: string
  poll_url: string
  status: string
  error_message: string
  expires_at: number
  created_at: string
  updated_at: string
  completed_at?: string | null
}

export interface IntelligenceAuditSnapshot {
  baseline_iq_score: number | null
  latest: IntelligenceAuditResult | null
  job: IntelligenceAuditJob | null
}

export interface IntelligenceStatusItem {
  target: IntelligenceProbeTarget
  probe: IntelligenceProbeSummary
  animation: IntelligenceArtifactMeta | null
  animation_run: IntelligenceProbePoint | null
  audit: IntelligenceAuditSnapshot | null
}

export interface IntelligenceStatusResponse {
  updated_at: string
  chanshui_base_url: string
  gateway_base_url: string
  gateway_configured: boolean
  items: IntelligenceStatusItem[]
}

export interface IntelligenceTargetInput {
  group_id?: number
  model?: string
  enabled?: boolean
  interval_seconds?: number
  animation_enabled?: boolean
  animation_interval_seconds?: number
  audit_enabled?: boolean
  audit_interval_seconds?: number
  audit_sections?: string[]
  audit_protocol?: string
  audit_timeout_seconds?: number
  baseline_iq_score?: number | null
  clear_baseline?: boolean
}

export interface IntelligenceSettings {
  audit_base_url: string
  effective_audit_base_url: string
  site_url: string
  chanshui_base_url: string
  audit_base_url_rejected?: boolean
  audit_base_url_reject_reason?: string
  site_url_rejected?: boolean
  site_url_reject_reason?: string
}

export interface IntelligenceSettingsInput {
  audit_base_url: string
}

export interface IntelligenceArtifact {
  id: number
  run_id: number
  target_id: number
  html: string
  html_bytes: number
  has_svg: boolean
  has_animation: boolean
  created_at: string
  render_url?: string
}

export const intelligenceAPI = {
  async status(): Promise<IntelligenceStatusResponse> {
    const { data } = await apiClient.get<IntelligenceStatusResponse>('/intelligence/status')
    return data
  },
  async runs(
    targetID: number,
    kind: 'reasoning' | 'animation' = 'reasoning',
    limit = 50,
    detectionId?: number
  ): Promise<IntelligenceProbeRunDetail[]> {
    const params: Record<string, unknown> = { target_id: targetID, kind, limit }
    if (detectionId) params.detection_id = detectionId
    const { data } = await apiClient.get<{ items: IntelligenceProbeRunDetail[] }>('/intelligence/runs', { params })
    return data.items || []
  },
  async detections(targetID: number, limit = 20): Promise<IntelligenceDetection[]> {
    const { data } = await apiClient.get<{ items: IntelligenceDetection[] }>('/intelligence/detections', {
      params: { target_id: targetID, limit }
    })
    return data.items || []
  },
  async createTarget(payload: IntelligenceTargetInput): Promise<IntelligenceProbeTarget> {
    const { data } = await apiClient.post<IntelligenceProbeTarget>('/admin/intelligence/targets', payload)
    return data
  },
  async updateTarget(id: number, payload: IntelligenceTargetInput): Promise<IntelligenceProbeTarget> {
    const { data } = await apiClient.put<IntelligenceProbeTarget>(`/admin/intelligence/targets/${id}`, payload)
    return data
  },
  async deleteTarget(id: number): Promise<void> {
    await apiClient.delete(`/admin/intelligence/targets/${id}`)
  },
  async runTarget(id: number, kind: 'probe' | 'animation' | 'audit'): Promise<void> {
    await apiClient.post(`/admin/intelligence/targets/${id}/run`, { kind })
  },
  async artifact(id: number): Promise<IntelligenceArtifact> {
    const { data } = await apiClient.get<IntelligenceArtifact>(`/intelligence/artifacts/${id}`)
    return data
  },
  async getSettings(): Promise<IntelligenceSettings> {
    const { data } = await apiClient.get<IntelligenceSettings>('/admin/intelligence/settings')
    return data
  },
  async updateSettings(payload: IntelligenceSettingsInput): Promise<IntelligenceSettings> {
    const { data } = await apiClient.put<IntelligenceSettings>('/admin/intelligence/settings', payload)
    return data
  }
}

export default intelligenceAPI
