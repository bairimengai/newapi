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
import { describe, expect, it } from 'vitest'

import { diagnosticSummary, hasKnownUsage } from '../trace-diagnostics'
import type { Trace } from '../types'

describe('shareable diagnostic evidence', () => {
  it('omits credentials echoed in errors and user identifiers while preserving retry evidence', () => {
    const trace: Trace = {
      id: 'req-1',
      created_at: 1,
      user_id: 42,
      token_id: 12,
      alias: 'a',
      line_id: 'daily',
      revision: 1,
      success: false,
      attempts_count: 1,
      failures_count: 1,
      first_packet_ms: 0,
      first_text_ms: null,
      complete_ms: 50,
      input_tokens: 0,
      output_tokens: 0,
      usage_source: 'unknown',
      response_written: false,
      error: 'Authorization: Bearer secret',
      attempts: [
        {
          number: 1,
          channel_id: 4,
          model: 'exact',
          line_id: 'daily',
          success: false,
          status: 503,
          error: 'prompt=private; key=sk-sensitive',
          error_code: 'upstream_error',
          elapsed_ms: 50,
          first_packet_ms: 0,
          first_text_ms: null,
          input_tokens: 0,
          output_tokens: 0,
          usage_source: 'unknown',
          response_written: false,
          quality: 'failure',
        },
      ],
    }
    const summary = diagnosticSummary(trace)
    expect(summary).not.toMatch(/secret|private|sensitive|user_id|token_id/)
    expect(JSON.parse(summary)).toMatchObject({
      input_tokens: null,
      output_tokens: null,
      attempts: [
        { channel_id: 4, error_code: 'upstream_error', input_tokens: null },
      ],
    })
  })
  it('keeps reported zero distinct from unknown or unrecognized usage sources', () => {
    expect(hasKnownUsage('upstream')).toBe(true)
    expect(hasKnownUsage('estimated')).toBe(true)
    expect(hasKnownUsage('')).toBe(false)
    expect(hasKnownUsage('unknown')).toBe(false)
    expect(hasKnownUsage('new_unrecognized_source')).toBe(false)
  })
})
