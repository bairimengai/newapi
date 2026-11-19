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

export type RoutingPreset = {
  id: number
  owner_id: number
  name: string
  description: string
  visibility: 'private' | 'admins'
  source_revision: number
  schema_version: number
  created_at: number
  favorite: boolean
  can_delete: boolean
}
export type PresetDetail = { preset: RoutingPreset; routing: Config['routing'] }
export type SavePreset = {
  name: string
  description: string
  visibility: 'private' | 'admins'
  source_revision: number
  client_id: string
  routing: Config['routing']
}
type Envelope<T> = { success: boolean; message?: string; data: T }

export const getPresets = (page: number) =>
  readManager<Page<RoutingPreset>>('/presets', { page })
export const getPreset = (id: number) =>
  readManager<PresetDetail>(`/presets/${id}`)
export async function savePreset(input: SavePreset): Promise<RoutingPreset> {
  const response = await api.post<Envelope<RoutingPreset>>(
    '/api/line-manager/presets',
    input
  )
  return requireServerSuccess(response.data).data
}
export async function favoritePreset(
  id: number,
  favorite: boolean
): Promise<void> {
  const response = await api.put<Envelope<unknown>>(
    `/api/line-manager/presets/${id}/favorite`,
    { favorite }
  )
  requireServerSuccess(response.data)
}
export async function deletePreset(id: number): Promise<void> {
  const response = await api.delete<Envelope<unknown>>(
    `/api/line-manager/presets/${id}`
  )
  requireServerSuccess(response.data)
}
