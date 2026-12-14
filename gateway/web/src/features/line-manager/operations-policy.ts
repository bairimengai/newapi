import { orderedModels, withModelOrder } from './quick-config'
import type { Config, HealthState, Pool } from './types'

type Override = NonNullable<
  NonNullable<Config['policies']>['overrides']
>[number]
export type Target = Pick<
  Override,
  'scope' | 'line_id' | 'alias' | 'channel_id' | 'model'
>
export type Section = 'health' | 'recovery'

function covers(parent: Target, child: Target) {
  if (parent.line_id !== child.line_id) return false
  if (parent.scope === 'line') return true
  if (parent.alias !== child.alias) return false
  return (
    parent.scope === 'alias' ||
    (parent.channel_id === child.channel_id && parent.model === child.model)
  )
}

export function policyFor(cfg: Config, target?: Target) {
  const result = { health: cfg.health, recovery: cfg.recovery }
  if (!target || !cfg.policies?.enabled) return result
  for (const scope of ['line', 'alias', 'candidate']) {
    const row = cfg.policies.overrides?.find(
      (o) => o.scope === scope && covers(o, target)
    )
    if (row?.health) result.health = row.health
    if (row?.recovery) result.recovery = row.recovery
  }
  return result
}

export function policyExceptions(
  cfg: Config,
  section: Section,
  target?: Target
) {
  return (cfg.policies?.overrides ?? []).filter(
    (o) =>
      o[section] && (!target || (o.scope !== target.scope && covers(target, o)))
  )
}

export function setPolicy(
  cfg: Config,
  target: Target | undefined,
  patch: Pick<Override, 'health' | 'recovery'>,
  overwrite: boolean
) {
  const next = structuredClone(cfg)
  const section: Section = patch.health ? 'health' : 'recovery'
  if (overwrite) {
    for (const row of policyExceptions(next, section, target)) {
      delete row[section]
    }
    if (next.policies) {
      next.policies.overrides = next.policies.overrides?.filter(
        (o) => o.health || o.recovery || o.quality
      )
    }
  }
  if (target) {
    next.policies ??= { enabled: true, overrides: [] }
    next.policies.enabled = true
    const overrides = (next.policies.overrides ??= [])
    const row = overrides.find(
      (o) => o.scope === target.scope && covers(o, target)
    )
    if (row) {
      if (target.scope !== 'candidate' && patch.health) {
        row.candidate_health_only = true
      }
      Object.assign(row, patch)
    } else {
      overrides.push({
        ...target,
        ...patch,
        ...(target.scope !== 'candidate' && patch.health
          ? { candidate_health_only: true }
          : {}),
      })
    }
  } else {
    if (patch.health) next.health = patch.health
    if (patch.recovery) next.recovery = patch.recovery
  }
  return next
}

export function switchCandidate(
  pool: Pool,
  id: number,
  name: string,
  stop: boolean,
  previous?: { id: number; name: string }
) {
  const rows = orderedModels(pool)
  const selected = rows.find(
    (r) => r.channel.id === id && r.model.name === name
  )
  if (!selected) throw new Error('Candidate unavailable')
  const ordered = withModelOrder(pool, [
    selected,
    ...rows.filter((r) => r !== selected),
  ])
  if (stop && previous) {
    const old = ordered.channels
      .find((c) => c.id === previous.id)
      ?.models.find((m) => m.name === previous.name)
    if (old && (previous.id !== id || previous.name !== name)) {
      old.enabled = false
    }
  }
  return ordered
}

export function healthFor(states: HealthState[], target: Target) {
  const applicable = states.filter((s) => {
    if (s.scope === 'route_line') return s.line_id === target.line_id
    if (s.scope === 'route_alias') {
      return s.line_id === target.line_id && s.alias === target.alias
    }
    if (s.scope === 'route_candidate') {
      return (
        s.line_id === target.line_id &&
        s.alias === target.alias &&
        s.channel_id === target.channel_id &&
        s.model === target.model
      )
    }
    return (
      s.channel_id === target.channel_id &&
      (!s.model || s.model === target.model)
    )
  })
  const local = applicable.find((s) => s.scope === 'route_candidate')
  const block =
    applicable.find((s) => s.status === 'disabled') ??
    applicable.find((s) => s.status === 'deprioritized')
  return { local, block }
}
