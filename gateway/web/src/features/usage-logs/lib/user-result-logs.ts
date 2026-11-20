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
import type { Trace } from '@/features/line-manager/types'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getAllLogs, getUserLogs } from '../api'
import { LOG_TYPE_ENUM } from '../constants'
import type { UsageLog } from '../data/schema'
import type { GetLogsParams } from '../types'
import { isViolationFeeLog, parseLogOther } from './format'

// Both native endpoints order newest first. A recovered request may have
// earlier error rows, and a request rejected before dispatch may have none.
function finalLog(trace: Trace, logs: UsageLog[]) {
  const matching = logs.filter(
    (log) =>
      log.user_id === trace.user_id &&
      log.request_id === trace.id &&
      log.token_id === trace.token_id
  )
  const errors = matching.filter((log) => log.type === LOG_TYPE_ENUM.ERROR)
  for (const log of matching) {
    const other = parseLogOther(log.other)
    if (
      log.type === LOG_TYPE_ENUM.CONSUME &&
      !isViolationFeeLog(other) &&
      (trace.status === 'success' ||
        trace.attempts_count === 1 ||
        other?.admin_info?.use_channel?.length === trace.attempts_count)
    ) {
      return log
    }
    if (
      log.type === LOG_TYPE_ENUM.ERROR &&
      trace.status !== 'success' &&
      (trace.attempts_count === 1 ||
        (trace.attempts_count > 0 &&
          (other?.admin_info?.use_channel?.length === trace.attempts_count ||
            errors.length === trace.attempts_count)))
    ) {
      return log
    }
  }
}

// Fetch a window for the visible page. If unrelated traffic fills that
// window, narrow the search to the outstanding requests, down to exact IDs.
export async function loadUserResultLogs(
  traces: Trace[],
  self: boolean,
  signal: AbortSignal
) {
  const linked: Record<string, UsageLog> = Object.create(null)
  const getLogs = self ? getUserLogs : getAllLogs
  async function collect(group: Trace[]): Promise<void> {
    signal.throwIfAborted()
    if (!group.length) return
    const params: GetLogsParams =
      group.length === 1
        ? { request_id: group[0].id }
        : {
            start_timestamp: Math.min(...group.map((row) => row.created_at)),
            end_timestamp:
              Math.max(
                ...group.map(
                  (row) => row.created_at + Math.ceil(row.complete_ms / 1000)
                )
              ) + 1,
          }
    const data = requireServerSuccess(
      await getLogs({ ...params, page_size: 100 })
    ).data
    const logs = (data?.items ?? []) as UsageLog[]
    const missing = group.filter((trace) => {
      const log = finalLog(trace, logs)
      if (log) linked[trace.id] = log
      return !log
    })
    if (
      group.length > 1 &&
      missing.length &&
      (data?.total ?? 0) > logs.length
    ) {
      const mid = Math.ceil(missing.length / 2)
      await collect(missing.slice(0, mid))
      await collect(missing.slice(mid))
    }
  }
  await collect(traces)
  return linked
}
