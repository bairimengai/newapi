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
import { z } from 'zod'

import {
  normalizeNotificationEvent,
  notificationEventLabels,
} from './notification-events'

const notificationEventSchema = z
  .string()
  .transform(normalizeNotificationEvent)
  .refine(
    (value) => Object.hasOwn(notificationEventLabels, value),
    'Select a supported notification event'
  )

const positive = z.number().int().min(1)
const ratio = z.number().min(0).max(1)
export const modelSchema = z.object({
  max_inflight: z.number().int().min(0).max(10000).optional(),
  position: z.number().int().nonnegative().optional(),
  mix_position: z.number().int().nonnegative().optional(),
  name: z
    .string()
    .min(1)
    .max(200)
    .refine(
      (value) => new TextEncoder().encode(value).length <= 200,
      'Model name exceeds 200 bytes'
    )
    .refine(
      (value) => value.trim() === value,
      'Model names must not contain leading or trailing whitespace'
    ),
  enabled: z.boolean(),
})
export const routeChannelSchema = z.object({
  id: positive,
  enabled: z.boolean(),
  priority: z.number().int(),
  weight: z.number().int().min(0),
  model_mode: z.enum(['rotate', 'priority']),
  models: z.array(modelSchema),
})
const mixTargetSchema = z.object({
  channel_id: positive,
  model: modelSchema.shape.name,
})
const weightedTargetSchema = mixTargetSchema.extend({
  weight: positive.max(1_000_000_000),
})
const mixGroupSchema = z.object({
  after_singles: z.number().int().nonnegative().optional(),
  id: z.string().trim().min(1),
  weight: positive.max(1_000_000_000),
  members: z
    .array(weightedTargetSchema.extend({ backup: mixTargetSchema.optional() }))
    .min(1),
})
export type MixTarget = z.infer<typeof mixTargetSchema>
export type MixGroup = z.infer<typeof mixGroupSchema>
export const poolSchema = z.object({
  alias: z.string().trim().min(1),
  mode: z.enum(['sequential', 'weighted', 'model_priority']),
  channels: z.array(routeChannelSchema),
  mix_ordered: z.boolean().optional(),
  mix_groups: z.array(mixGroupSchema).optional(),
  mix_singles: z.array(weightedTargetSchema).optional(),
})
export const lineSchema = z.object({
  id: z.string().trim().min(1),
  version: positive,
  enabled: z.boolean(),
  pools: z.array(poolSchema),
  fallbacks: z.array(z.string()).optional(),
  skip_failed_models: z.boolean().optional(),
  budget: z.object({
    candidate: z.number().int().min(0),
    channel: z.number().int().min(0),
    line: z.number().int().min(0),
    total: z.number().int().min(0),
    timeout_ms: z.number().int().min(0).max(86400000),
  }),
})
export const qualitySchema = z.object({
  max_first_text_ms: z.number().int().min(0).optional(),
  min_output_tokens: z.number().int().min(0),
  max_output_tokens: z.number().int().min(0),
  allow_estimated_tokens: z.boolean(),
  unknown_usage: z.enum(['observe', 'fail']),
  require_text: z.boolean(),
  empty_is_failure: z.boolean(),
})

export const healthSchema = z.object({
  window_seconds: positive.max(604800),
  min_samples: positive.max(100000),
  max_samples: z.number().int().min(0).max(100000),
  comparison: z.enum(['success_below', 'failure_at_least']),
  success_threshold: ratio,
  failure_threshold: ratio,
  instant_failure: z.boolean(),
  action: z.enum(['disable', 'deprioritize', 'observe']),
  scope: z.enum(['model', 'channel', 'both']),
})

export const recoverySchema = z.object({
  mode: z.enum(['inspect', 'restore']).optional(),
  coverage_mode: z.enum(['', 'per_alias', 'all']).optional(),
  cooldown_seconds: z.number().int().min(0).max(604800).optional(),
  probe_interval_ms: z.number().int().min(0).max(60000).optional(),
  enabled: z.boolean(),
  interval_seconds: z.number().int().min(10).max(604800),
  attempts: positive.max(100),
  successes: positive.max(100),
  consecutive: z.boolean(),
  timezone: z.string().min(1),
  start_hour: z.number().int().min(0).max(23),
  end_hour: z.number().int().min(0).max(24),
  timeout_seconds: positive.max(300),
})

export const configSchema = z
  .object({
    model_order: z.record(z.string(), z.array(positive)).optional(),
    routing: z.object({
      lines: z.array(lineSchema),
      bindings: z.object({
        global: z.string().optional(),
        groups: z.record(z.string(), z.string()).optional(),
        tokens: z.record(z.string(), z.string()).optional(),
      }),
    }),
    quality: qualitySchema,
    health: healthSchema,
    recovery: recoverySchema,
    maintenance: z.boolean().optional(),
    automatic_probes_paused: z.boolean().optional(),
    notifications: z.object({
      enabled: z.boolean(),
      recipients: z.array(z.email()).max(20),
      max_retries: positive.max(20),
      events: z.array(notificationEventSchema).max(50).nullish(),
      digest_seconds: z.number().int().min(0).max(604800).optional(),
      failure_window_seconds: z.number().int().min(0).max(3600).optional(),
      failure_min_requests: z.number().int().min(0).max(10000).optional(),
      failure_percent: z.number().int().min(0).max(100).optional(),
      merge_window_seconds: z.number().int().min(0).max(86400).optional(),
      max_per_minute: z.number().int().min(0).max(120).optional(),
      groups: z
        .array(
          z.object({
            id: z
              .string()
              .regex(/^[a-z0-9_-]{1,64}$/)
              .refine(
                (value) => value !== 'default',
                'The default notification group ID is reserved'
              ),
            name: z.string().max(120),
            enabled: z.boolean(),
            recipients: z.array(z.email()).max(20),
            events: z.array(notificationEventSchema).max(50).nullish(),
          })
        )
        .max(20)
        .nullish(),
    }),
    policies: z
      .object({
        enabled: z.boolean(),
        templates: z
          .array(
            z.object({
              name: z.string().trim().min(1).max(80),
              policy: z.object({
                quality: qualitySchema,
                health: healthSchema,
                recovery: recoverySchema,
              }),
            })
          )
          .max(100)
          .optional(),
        shared: z
          .object({
            quality: qualitySchema,
            health: healthSchema,
            recovery: recoverySchema,
          })
          .nullish(),
        overrides: z
          .array(
            z.object({
              scope: z.enum(['line', 'alias', 'candidate']),
              candidate_health_only: z.boolean().optional(),
              line_id: z.string().min(1),
              alias: z.string().optional(),
              channel_id: positive.optional(),
              model: z.string().optional(),
              quality: qualitySchema.optional(),
              health: healthSchema.optional(),
              recovery: recoverySchema.optional(),
            })
          )
          .max(10000)
          .nullish(),
      })
      .optional(),
    probes: z
      .object({
        cost_currency: z
          .union([z.literal(''), z.string().regex(/^[A-Z]{3}$/)])
          .optional(),
        cost_contracts: z
          .array(
            z.object({
              channel_id: positive,
              model: z.string().min(1).max(200),
              channel_fingerprint: z.string().regex(/^[a-f0-9]{64}$/),
              max_cost_micros: z.number().int().min(1).max(1e12),
              reference: z.string().trim().min(1).max(1000),
              valid_until: z.number().int().positive(),
            })
          )
          .max(1000)
          .nullish(),
        timezone: z.string(),
        daily_calls: z.number().int().min(0).max(1e12),
        daily_tokens: z.number().int().min(0).max(1e12),
        daily_cost_micros: z.number().int().min(0).max(1e12),
        target_daily_calls: z.number().int().min(0).max(1e12),
        target_daily_tokens: z.number().int().min(0).max(1e12),
        target_daily_cost_micros: z.number().int().min(0).max(1e12),
        max_output_tokens: z.number().int().min(0).max(4096),
        input_token_reserve: z.number().int().min(0).max(1000000),
      })
      .optional(),
    diagnostics: z
      .object({
        probe_days: z.number().int().min(0).max(3650).optional(),
        notification_days: z.number().int().min(0).max(3650).optional(),
        health_window_days: z.number().int().min(0).max(3650).optional(),
        maintenance_days: z.number().int().min(0).max(3650).optional(),
        enabled: z.boolean(),
        detail_days: z.number().int().min(0).max(3650),
        summary_days: z.number().int().min(0).max(3650),
        batch_size: z.number().int().min(0).max(2000),
      })
      .optional(),
    execution: z
      .object({
        retry_base_ms: z.number().int().min(0).max(3600000).optional(),
        retry_max_ms: z.number().int().min(0).max(3600000).optional(),
        disable_backoff: z.boolean().optional(),
        max_inflight_per_channel: z.number().int().min(0).max(10000).optional(),
        max_queued_per_channel: z.number().int().min(0).max(10000).optional(),
        queue_timeout_ms: z.number().int().min(0).max(3600000).optional(),
        attempt_timeout_ms: z.number().int().min(0).max(3600000).optional(),
        first_response_timeout_ms: z
          .number()
          .int()
          .min(0)
          .max(3600000)
          .optional(),
        stream_idle_timeout_ms: z.number().int().min(0).max(3600000).optional(),
      })
      .optional(),
  })
  .superRefine((config, ctx) => {
    if (
      config.execution &&
      (config.execution.retry_max_ms || 2000) <
        (config.execution.retry_base_ms || 100)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['execution', 'retry_max_ms'],
        message:
          'Maximum retry delay must not be shorter than the initial delay',
      })
    }
    const notificationIDs = new Set<string>()
    for (const [index, group] of (
      config.notifications.groups ?? []
    ).entries()) {
      if (notificationIDs.has(group.id)) {
        ctx.addIssue({
          code: 'custom',
          path: ['notifications', 'groups', index, 'id'],
          message: 'Notification group IDs must be unique',
        })
      }
      notificationIDs.add(group.id)
    }
    if (
      config.diagnostics &&
      (config.diagnostics.summary_days || 90) <
        (config.diagnostics.detail_days || 30)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['diagnostics', 'summary_days'],
        message: 'Summary retention must not be shorter than detail retention',
      })
    }
    const ids = new Set<string>()
    for (const [index, line] of config.routing.lines.entries()) {
      if (ids.has(line.id)) {
        ctx.addIssue({
          code: 'custom',
          path: ['routing', 'lines', index, 'id'],
          message: 'Line IDs must be unique',
        })
      }
      ids.add(line.id)
      const aliases = new Set<string>()
      for (const [poolIndex, pool] of line.pools.entries()) {
        if (aliases.has(pool.alias)) {
          ctx.addIssue({
            code: 'custom',
            path: ['routing', 'lines', index, 'pools', poolIndex, 'alias'],
            message: 'Model aliases must be unique within a line',
          })
        }
        aliases.add(pool.alias)
      }
    }
    if (
      config.quality.max_output_tokens > 0 &&
      config.quality.min_output_tokens > config.quality.max_output_tokens
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['quality', 'max_output_tokens'],
        message: 'Maximum tokens must not be below minimum tokens',
      })
    }
    if (
      config.notifications.enabled &&
      config.notifications.recipients.length === 0 &&
      !(config.notifications.groups ?? []).some(
        (group) => group.enabled && group.recipients.length > 0
      )
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['notifications', 'recipients'],
        message: 'Email alerts require at least one recipient',
      })
    }
    if (
      config.health.max_samples > 0 &&
      config.health.max_samples < config.health.min_samples
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['health', 'max_samples'],
        message: 'Maximum samples must not be below minimum samples',
      })
    }
  })

export type Config = z.infer<typeof configSchema>
export type Line = z.infer<typeof lineSchema>
export type Pool = z.infer<typeof poolSchema>
export type RouteChannel = z.infer<typeof routeChannelSchema>
export type ConfigRevision = { revision: number; config: Config }
export type Preview = { impacts: string[]; warnings: string[] }
export type Version = {
  id: number
  created_at: number
  actor_id: number
  note: string
}
export type NativeChannel = {
  priority?: number
  id: number
  name: string
  status: number
  models: string
  group: string
}
export type HealthState = {
  auto_disabled?: boolean
  key: string
  scope?: string
  line_id?: string
  alias?: string
  effective_min_samples?: number
  channel_id: number
  model: string
  status: string
  epoch: number
  samples: number
  failures: number
  success_rate: number
  updated_at: number
  reason: string
  force_until: number
  next_probe: number
}
export type CandidateEdit = {
  scope: 'route_candidate'
  line_id: string
  alias: string
  channel_id: number
  model: string
  epoch: number
  status: 'available' | 'deprioritized' | 'disabled'
}
export type StateAction = {
  key: string
  action: 'disable' | 'enable' | 'force' | 'probe' | 'cancel_force'
  duration_seconds: number
  reason: string
}
export type Status = {
  ready: boolean
  revision: number
  worker_running: boolean
  single_instance: boolean
}
export type Page<T> = { items: T[]; total: number }
export type Attempt = {
  protocol?: string
  result_state?: string
  task_id?: string
  upstream_task_id?: string
  session_established?: boolean
  phase?: string
  channel_name?: string
  returned_model?: string
  upstream_request_id?: string
  upstream_status?: number
  selection_reason?: string
  number: number
  channel_id: number
  model: string
  line_id: string
  success: boolean
  status: number
  error: string
  error_code: string
  elapsed_ms: number
  started_ms?: number
  first_packet_ms: number | null
  first_text_ms: number | null
  input_tokens: number
  output_tokens: number
  usage_source: string
  response_written: boolean
  quality: string
  quality_reason?: string
}
export type Trace = {
  start_concurrency?: number
  status?: string
  quality?: string
  group_name?: string
  binding_source?: string
  actual_line_id?: string
  details_expired?: boolean
  id: string
  created_at: number
  user_id: number
  token_id: number
  alias: string
  line_id: string
  revision: number
  success: boolean
  attempts_count: number
  failures_count: number
  first_packet_ms: number | null
  first_text_ms: number | null
  complete_ms: number
  started_ms?: number
  input_tokens: number
  output_tokens: number
  usage_source: string
  response_written: boolean
  error: string
  attempts?: Attempt[]
}
export type Incident = {
  id: number
  created_at: number
  kind: string
  key: string
  request_id: string
  detail: string
  delivery: string
  tries: number
  next_attempt: number
  last_error: string
}

export function newLine(): Line {
  return {
    id: '',
    version: 1,
    enabled: true,
    pools: [],
    fallbacks: [],
    budget: { candidate: 2, channel: 3, line: 4, total: 6, timeout_ms: 120000 },
  }
}
export function newPool(): Pool {
  return { alias: '', mode: 'model_priority', channels: [] }
}
export function newChannel(id = 0): RouteChannel {
  return {
    id,
    enabled: true,
    priority: 0,
    weight: 1,
    model_mode: 'rotate',
    models: [],
  }
}
