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
import type { Incident, Page } from './types'

export type Notification = {
  id: number
  case_id: string
  group_id: string
  event_count: number
  status: string
  created_at: number
  due_at: number
  tries: number
  last_error: string
  resend_of: number
  actor_id: number
  note: string
}
export type NotificationDelivery = {
  id: number
  notification_id: number
  try_number: number
  started_at: number
  finished_at: number
  status: string
  error: string
}
export type NotificationCase = {
  details_expired?: boolean
  id: string
  entity_key: string
  rule_version: number
  active_epoch: number
  status: string
  created_at: number
  updated_at: number
  last_event_id: number
  event_count: number
}
export type NotificationStatus = {
  enabled: boolean
  pending: number
  sending: number
  failed: number
  oldest_pending_seconds: number
  unbatched_events: number
  attempts_last_hour: number
  accepted_last_hour: number
  failed_last_hour: number
  unknown_last_hour: number
  worker_running: boolean
  worker_scope: 'process' | 'cluster_controller_lease'
  worker_state: 'running' | 'stopped' | 'unavailable'
  worker_lease_expires_at?: number
  counter_scope: 'database' | 'cluster_database'
  single_instance: boolean
  delivery_semantics: string
}
export type NotificationDetail = {
  notification: Notification
  events: Incident[] | null
  deliveries: NotificationDelivery[] | null
}
export const getNotifications = (
  page: number,
  status: string,
  caseID: string
) =>
  readManager<Page<Notification>>('/notifications', {
    page,
    page_size: 20,
    status,
    case_id: caseID,
  })
export const getNotification = (id: number) =>
  readManager<NotificationDetail>(`/notifications/${id}`)
export const getNotificationCases = (page: number) =>
  readManager<Page<NotificationCase>>('/notifications/cases', {
    page,
    page_size: 20,
  })
export const getNotificationStatus = () =>
  readManager<NotificationStatus>('/notifications/status')
export async function resendNotification(input: {
  id: number
  request_id: string
  note: string
}): Promise<Notification> {
  const response = await api.post<{
    success: boolean
    message?: string
    data: Notification
  }>(`/api/line-manager/notifications/${input.id}/resend`, {
    request_id: input.request_id,
    note: input.note,
  })
  return requireServerSuccess(response.data).data
}
