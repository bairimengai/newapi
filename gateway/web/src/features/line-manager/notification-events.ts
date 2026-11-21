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
export const notificationEventLabels: Record<string, string> = {
  service_impact: 'Service impact requiring action',
  automatic_penalty: 'Automatic penalty',
  request_switch: 'Request channel switch',
  no_backup: 'No backup available',
  recovered: 'Recovery succeeded',
  force_enabled: 'Force enabled',
  force_cancelled: 'Force cancelled',
  force_expired: 'Force expired',
  manual_enable: 'Manually enabled',
  manual_disable: 'Manually disabled',
  probe_requested: 'Probe requested',
  statistics_restarted: 'Statistics restarted',
}

export function normalizeNotificationEvent(value: string): string {
  if (value === 'disabled') return 'automatic_penalty'
  if (value === 'fault_switch') return 'request_switch'
  return value
}
