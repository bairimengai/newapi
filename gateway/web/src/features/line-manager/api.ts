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

import type {
  Config,
  ConfigRevision,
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
export async function previewConfig(config: Config): Promise<Preview> {
  const response = await api.post<Envelope<Preview>>(`${prefix}/preview`, {
    config,
  })
  return requireServerSuccess(response.data).data
}
export async function publishConfig(body: {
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
