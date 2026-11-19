/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { readManager } from './api'
import type { Config, Page } from './types'

export type ProbeTask = {
  details_expired?: boolean
  id: string
  key: string
  batch_id?: string
  mode?: string
  status: string
  created_at: number
  planned: number
  actual: number
  successes: number
  unknown_usage: number
  reason: string
}
export type ProbeAttempt = {
  line_id?: string
  alias?: string
  policy_version?: number
  quality_reason?: string
  id: string
  task_id: string
  channel_id: number
  model: string
  status: string
  outcome: string
  usage_source: string
  reserved_tokens: number
  accounted_tokens: number
  input_tokens: number | null
  output_tokens: number | null
  reason: string
}
export type ProbeBatch = {
  id: string
  mode: string
  status: string
  created_at: number
  reason: string
}
export type ProbeBudget = {
  config: NonNullable<Config['probes']>
  day: string
  strict_cost_supported: boolean
  ledgers: {
    id: string
    scope: string
    day: string
    calls: number
    tokens: number
    unknown: number
  }[]
  total: number
}
type Params = Record<string, string | number | undefined>
export const getProbeBudgets = (params: Params) =>
  readManager<ProbeBudget>('/probes/budgets', params)
export const getProbeAttempts = (params: Params) =>
  readManager<Page<ProbeAttempt>>('/probes/attempts', params)
export const getProbeBatches = (params: Params) =>
  readManager<Page<ProbeBatch>>('/probes/batches', params)
export const getProbeBatch = (id: string) =>
  readManager<{
    batch: ProbeBatch
    tasks: ProbeTask[]
    actions?: {
      id: number
      actor: number
      action: string
      reason: string
      created_at: number
    }[]
  }>(`/probes/batches/${encodeURIComponent(id)}`)
export const getProbeTask = (id: string) =>
  readManager<{ task: ProbeTask; attempts: ProbeAttempt[] }>(
    `/probes/tasks/${encodeURIComponent(id)}`
  )
export async function getProbeTasks(params: Params): Promise<Page<ProbeTask>> {
  const response = await api.get<{
    success: boolean
    data: ProbeTask[]
    meta: { total: number }
  }>('/api/line-manager/probes/tasks', { params, disableDuplicate: true })
  const value = requireServerSuccess(response.data)
  return {
    items: value.data ?? [],
    total: value.meta?.total ?? value.data?.length ?? 0,
  }
}
export async function mutateProbe<T = unknown>(
  path: string,
  body: unknown
): Promise<T> {
  const response = await api.post<{ success: boolean; data: T }>(
    `/api/line-manager/probes${path}`,
    body
  )
  return requireServerSuccess(response.data).data
}
