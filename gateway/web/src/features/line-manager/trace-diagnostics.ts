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
import type { Trace } from './types'

export function hasKnownUsage(source: string): boolean {
  return source === 'upstream' || source === 'estimated'
}

// Use an allowlist: upstream error messages may contain echoed request bodies,
// credentials or URLs. They remain in the protected detail view, not the copy.
export function diagnosticSummary(trace: Trace): string {
  return JSON.stringify(
    {
      request_id: trace.id,
      revision: trace.revision,
      status: trace.status ?? 'unknown',
      line_id: trace.line_id,
      actual_line_id: trace.actual_line_id,
      model: trace.alias,
      attempts_count: trace.attempts_count,
      failures_count: trace.failures_count,
      first_packet_ms: trace.first_packet_ms,
      first_text_ms: trace.first_text_ms,
      complete_ms: trace.complete_ms,
      usage_source: trace.usage_source || 'unknown',
      input_tokens: hasKnownUsage(trace.usage_source)
        ? trace.input_tokens
        : null,
      output_tokens: hasKnownUsage(trace.usage_source)
        ? trace.output_tokens
        : null,
      response_written: trace.response_written,
      free_text_errors_omitted: true,
      attempts: (trace.attempts ?? []).map((attempt) => ({
        number: attempt.number,
        channel_id: attempt.channel_id,
        model: attempt.model,
        status: attempt.status,
        error_code: /^[a-zA-Z0-9_.-]{1,100}$/.test(attempt.error_code)
          ? attempt.error_code
          : undefined,
        success: attempt.success,
        started_ms: attempt.started_ms,
        elapsed_ms: attempt.elapsed_ms,
        first_packet_ms: attempt.first_packet_ms,
        first_text_ms: attempt.first_text_ms,
        usage_source: attempt.usage_source || 'unknown',
        input_tokens: hasKnownUsage(attempt.usage_source)
          ? attempt.input_tokens
          : null,
        output_tokens: hasKnownUsage(attempt.usage_source)
          ? attempt.output_tokens
          : null,
      })),
    },
    null,
    2
  )
}
