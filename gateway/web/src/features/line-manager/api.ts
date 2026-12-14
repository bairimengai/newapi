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
import {
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type {
  Config,
  ConfigRevision,
  CandidateEdit,
  HealthState,
  NativeChannel,
  Preview,
  StateAction,
  Status,
  Version,
} from './types'

const prefix = '/api/line-manager'
export type TraceQuery = Record<string, string | number | boolean | undefined>
type Envelope<T> = { success: boolean; message?: string; data: T }

export async function readManager<T>(
  path: string,
  params?: Record<string, string | number | boolean | undefined>
): Promise<T> {
  const response = await api.get<Envelope<T>>(`${prefix}${path}`, {
    params,
    disableDuplicate: true,
  })
  return requireServerSuccess(response.data).data
}
export const getConfig = () => readManager<ConfigRevision>('/config')
export const getChannels = () => readManager<NativeChannel[]>('/channels')
export const getStates = () => readManager<HealthState[]>('/states')
export const getStatus = () => readManager<Status>('/status')
export const getVersions = () => readManager<Version[]>('/versions')

export type Traffic = {
  inflight: number | null
  queued: number | null
  requests_last_minute: number
  redistribution_supported: boolean
  channels: { channel_id: number; inflight: number; queued: number }[] | null
  retry_capability_at?: number
}

export async function getTraffic(retryCapabilityAt = 0): Promise<Traffic> {
  if (Date.now() >= retryCapabilityAt) {
    try {
      const traffic = await readManager<Traffic>('/traffic')
      if (traffic && Array.isArray(traffic.channels)) return traffic
      throw new Error('Invalid traffic response')
    } catch (error) {
      if (getServerErrorStatus(error) !== 404) throw error
    }
    retryCapabilityAt = Date.now() + 60000
  }
  const end = Math.floor(Date.now() / 1000)
  const [diagnostics, traces] = await Promise.all([
    readManager<{
      execution?: {
        limited_channel_inflight: number | null
        channel_queued: number | null
        admission_available?: boolean
      }
    }>('/diagnostics'),
    readManager<{ total: number }>('/traces', {
      start_time: end - 59,
      end_time: end,
      page: 1,
      page_size: 1,
    }),
  ])
  const admission = diagnostics.execution
  return {
    inflight:
      admission?.admission_available === false
        ? null
        : (admission?.limited_channel_inflight ?? null),
    queued:
      admission?.admission_available === false
        ? null
        : (admission?.channel_queued ?? null),
    requests_last_minute: traces.total,
    channels: null,
    redistribution_supported: false,
    retry_capability_at: retryCapabilityAt,
  }
}

export async function redistributeQueue(channelID: number) {
  const response = await api.post<Envelope<{ signaled: number }>>(
    `${prefix}/channels/${channelID}/redistribute`
  )
  return requireServerSuccess(response.data).data
}
export async function previewConfig(
  config: Config,
  quick = false
): Promise<Preview> {
  const response = await api.post<Envelope<Preview>>(`${prefix}/preview`, {
    ...(quick && { quick_enable: true }),
    config,
  })
  return requireServerSuccess(response.data).data
}
export async function publishConfig(body: {
  quick_enable?: boolean
  candidate_edits?: CandidateEdit[]
  expected_revision: number
  config: Config
  note: string
}): Promise<ConfigRevision> {
  const response = await api.put<Envelope<ConfigRevision>>(
    `${prefix}/config`,
    body
  )
  return requireServerSuccess(response.data).data
}
export async function rollbackConfig(body: {
  revision: number
  expected_revision: number
  note: string
}): Promise<ConfigRevision> {
  const response = await api.post<Envelope<ConfigRevision>>(
    `${prefix}/rollback`,
    body
  )
  return requireServerSuccess(response.data).data
}
const healthActionFields = {
  'enable-auto': 'enabled',
  'probe-auto': 'queued',
  'disable-selected': 'disabled',
  'probe-disabled': 'queued',
} as const

export type BulkHealthAction = keyof typeof healthActionFields

export async function changeSelectedHealth(
  target: Pick<HealthState, 'key' | 'epoch'>,
  action: BulkHealthAction
) {
  const response = await api.post<Envelope<Record<string, boolean>>>(
    `${prefix}/states/${action}`,
    { key: target.key, epoch: target.epoch }
  )
  return requireServerSuccess(response.data).data[healthActionFields[action]]
}

export async function changeState(body: StateAction): Promise<void> {
  const response = await api.post<Envelope<unknown>>(
    `${prefix}/states/action`,
    body
  )
  requireServerSuccess(response.data)
}

export async function exportTraces(params: TraceQuery): Promise<string> {
  const response = await api.get<string>(`${prefix}/traces/export`, {
    params,
    responseType: 'text',
    disableDuplicate: true,
  })
  if (!String(response.headers['content-type']).includes('text/csv')) {
    throw new Error('The server did not return a CSV export')
  }
  return response.data.replace(/^\uFEFF/, '')
}
