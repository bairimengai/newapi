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
import {
  configSchema,
  type Config,
  type Line,
  type NativeChannel,
  type Pool,
} from './types'

export function aliasExists(
  alias: string,
  lines: Line[],
  channels: NativeChannel[]
) {
  return (
    lines.some((line) =>
      line.pools.some((pool) => pool.alias.trim() === alias)
    ) ||
    channels.some((channel) =>
      channel.models.split(',').some((model) => model.trim() === alias)
    )
  )
}

export type CandidateSelection = {
  lineID: string
  alias: string
  channelID: number
}
export type CandidatePatch = {
  weight?: number
  priority?: number
  enabled?: boolean
}

export function copyLine(config: Config, lineID: string): Config {
  const next = structuredClone(config)
  const original = next.routing.lines.find((line) => line.id === lineID)
  if (!original) throw new Error('Line not found')
  let suffix = 1
  while (
    next.routing.lines.some((line) => line.id === `${lineID}-copy-${suffix}`)
  ) {
    suffix++
  }
  const copy = structuredClone(original)
  copy.id = `${lineID}-copy-${suffix}`
  next.routing.lines.push(copy)
  if (next.policies?.overrides) {
    next.policies.overrides.push(
      ...next.policies.overrides
        .filter((rule) => rule.line_id === lineID)
        .map((rule) => ({ ...structuredClone(rule), line_id: copy.id }))
    )
  }
  return configSchema.parse(next)
}

// Apply the whole batch to an isolated copy, then validate once. A failed
// selection or value cannot leave a partially modified draft behind.
export function patchCandidates(
  config: Config,
  selected: CandidateSelection[],
  patch: CandidatePatch
): Config {
  if (selected.length === 0) throw new Error('Select at least one candidate')
  const next = structuredClone(config)
  for (const item of selected) {
    const channel = next.routing.lines
      .find((line) => line.id === item.lineID)
      ?.pools.find((pool) => pool.alias === item.alias)
      ?.channels.find((candidate) => candidate.id === item.channelID)
    if (!channel) throw new Error('A selected candidate no longer exists')
    Object.assign(channel, patch)
  }
  return configSchema.parse(next)
}

export function applyLineStrategy(
  config: Config,
  lineID: string,
  mode: 'equal' | 'first' | 'primary'
): Config {
  const next = structuredClone(config)
  const line = next.routing.lines.find((item) => item.id === lineID)
  if (!line) throw new Error('Line not found')
  for (const pool of line.pools) {
    pool.mode = mode === 'primary' ? 'sequential' : 'weighted'
    for (const [index, channel] of pool.channels.entries()) {
      channel.priority = mode === 'primary' && index === 0 ? 100 : 0
      channel.weight = mode === 'first' && index === 0 ? 4 : 1
    }
  }
  return configSchema.parse(next)
}

export function restoreRouting(
  config: Config,
  routing: Config['routing'],
  includeBindings: boolean
): Config {
  const next = structuredClone(config)
  const restored = new Map<string, Line>(
    routing.lines.map((line) => [line.id, structuredClone(line)])
  )
  next.routing.lines = next.routing.lines.map((line) => {
    const replacement = restored.get(line.id)
    restored.delete(line.id)
    return replacement ?? line
  })
  next.routing.lines.push(...restored.values())
  if (includeBindings) next.routing.bindings = structuredClone(routing.bindings)
  return configSchema.parse(next)
}

export const poolModeLabels = {
  model_priority: 'Model call order',
  weighted: 'Weighted allocation',
  sequential: 'Sequential rotation',
} as const

export function orderedModels(pool: Pool) {
  const channels = [...pool.channels]
  if (pool.mode !== 'model_priority') {
    channels.sort((a, b) => b.priority - a.priority)
  }
  const rows = channels.flatMap((channel) =>
    channel.models.map((model) => ({ channel, model }))
  )
  if (pool.mode === 'model_priority') {
    rows.sort(
      (a, b) => (a.model.position || Infinity) - (b.model.position || Infinity)
    )
  }
  return rows
}

export function withModelOrder(
  pool: Pool,
  rows: ReturnType<typeof orderedModels>
): Pool {
  const positions = new Map(
    rows.map(({ channel, model }, i) => [
      JSON.stringify([channel.id, model.name]),
      i + 1,
    ])
  )
  return {
    ...pool,
    mode: 'model_priority',
    channels: pool.channels.map((channel) => ({
      ...channel,
      models: channel.models.map((model) => ({
        ...model,
        position: positions.get(JSON.stringify([channel.id, model.name])),
      })),
    })),
  }
}
