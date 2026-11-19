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
import type { Config } from '../types'

export function configFixture(): Config {
  return {
    routing: {
      lines: [
        {
          id: 'daily',
          version: 1,
          enabled: true,
          fallbacks: [],
          pools: [
            {
              alias: 'a',
              mode: 'sequential',
              channels: [
                {
                  id: 1,
                  enabled: true,
                  priority: 10,
                  weight: 3,
                  model_mode: 'rotate',
                  models: [
                    { name: 'model-one', enabled: true },
                    { name: 'model-two', enabled: true },
                  ],
                },
              ],
            },
          ],
          budget: {
            candidate: 2,
            channel: 3,
            line: 4,
            total: 6,
            timeout_ms: 120000,
          },
        },
      ],
      bindings: { global: 'daily', groups: {}, tokens: {} },
    },
    quality: {
      min_output_tokens: 0,
      max_output_tokens: 0,
      allow_estimated_tokens: false,
      unknown_usage: 'observe',
      require_text: false,
      empty_is_failure: true,
    },
    health: {
      window_seconds: 600,
      min_samples: 20,
      max_samples: 100,
      comparison: 'success_below',
      success_threshold: 0.8,
      failure_threshold: 0.2,
      instant_failure: false,
      action: 'disable',
      scope: 'model',
    },
    recovery: {
      enabled: false,
      interval_seconds: 300,
      attempts: 3,
      successes: 2,
      consecutive: true,
      timezone: 'Asia/Shanghai',
      start_hour: 0,
      end_hour: 24,
      timeout_seconds: 30,
    },
    notifications: { enabled: false, recipients: [], max_retries: 5 },
  }
}

export const nativeChannels = [
  {
    id: 1,
    name: 'Primary',
    status: 1,
    models: 'model-one,model-two',
    group: 'default',
  },
]
