import type { MixGroup, MixTarget, Pool } from './types'

export const targetKey = (v: MixTarget) =>
  JSON.stringify([v.channel_id, v.model])
export function mixedTargets(pool: Pool) {
  return pool.channels.flatMap((ch) =>
    ch.models.map((m) => ({ channel_id: ch.id, model: m.name }))
  )
}
export function mixedLayout(pool: Pool) {
  const groups = pool.mix_groups ?? []
  const members = new Set(groups.flatMap((g) => g.members.map(targetKey)))
  const backups = new Set(
    groups.flatMap((g) =>
      g.members.flatMap((m) => (m.backup ? [targetKey(m.backup)] : []))
    )
  )
  const singles = new Map(
    (pool.mix_singles ?? []).map((m) => [targetKey(m), m.weight])
  )
  const outside = [
    ...(pool.mix_singles ?? []).map(({ channel_id, model }) => ({
      channel_id,
      model,
    })),
    ...mixedTargets(pool).filter(
      (m) => !members.has(targetKey(m)) && !singles.has(targetKey(m))
    ),
  ]
  const positions = new Map<string, number>()
  for (const ch of pool.channels) {
    for (const m of ch.models) {
      if (m.mix_position) {
        positions.set(
          targetKey({ channel_id: ch.id, model: m.name }),
          m.mix_position
        )
      }
    }
  }
  if (positions.size) {
    outside.sort(
      (a, b) =>
        (positions.get(targetKey(a)) ?? Number.MAX_SAFE_INTEGER) -
        (positions.get(targetKey(b)) ?? Number.MAX_SAFE_INTEGER)
    )
  }
  const activeSingles = outside.filter(
    (m) => !backups.has(targetKey(m)) || singles.has(targetKey(m))
  )
  const total =
    groups.reduce((sum, g) => sum + g.weight, 0) +
    activeSingles.reduce((sum, m) => sum + (singles.get(targetKey(m)) ?? 1), 0)
  return { groups, backups, singles, outside, total }
}
export type MixedEntry = { group: MixGroup } | { single: MixTarget }

export function mixedEntries(
  layout: ReturnType<typeof mixedLayout>
): MixedEntry[] {
  const { groups, outside, backups, singles } = layout
  const active = outside.filter(
    (m) => singles.has(targetKey(m)) || !backups.has(targetKey(m))
  )
  const slots: MixGroup[][] = Array.from(
    { length: active.length + 1 },
    () => []
  )
  for (const g of groups) {
    slots[Math.min(g.after_singles ?? 0, active.length)].push(g)
  }
  const entries: MixedEntry[] = []
  for (const [i, slot] of slots.entries()) {
    entries.push(...slot.map((group) => ({ group })))
    if (active[i]) entries.push({ single: active[i] })
  }
  return entries
}

export function moveMixedEntry(
  pool: Pool,
  entries: MixedEntry[],
  from: number,
  to: number
): Pool {
  if (!entries[from] || !entries[to] || from === to) return pool
  const ordered = [...entries]
  const [moving] = ordered.splice(from, 1)
  ordered.splice(to, 0, moving)
  const groups: MixGroup[] = []
  const positions = new Map<string, number>()
  for (const e of ordered) {
    if ('group' in e) groups.push({ ...e.group, after_singles: positions.size })
    else positions.set(targetKey(e.single), positions.size + 1)
  }
  return {
    ...pool,
    mix_groups: groups.length ? groups : undefined,
    channels:
      'group' in moving
        ? pool.channels
        : pool.channels.map((ch) => ({
            ...ch,
            models: ch.models.map((m) => {
              const pos = positions.get(
                targetKey({ channel_id: ch.id, model: m.name })
              )
              return m.mix_position === pos ? m : { ...m, mix_position: pos }
            }),
          })),
  }
}
// Exchange routing positions, including references from designated backups. Physical
// model settings (enabled and max_inflight) remain attached to the actual target.
export function swapMixTargets(
  pool: Pool,
  from: MixTarget,
  to: MixTarget
): Pool {
  const a = targetKey(from),
    b = targetKey(to)
  if (a === b) return pool
  function exchanged(r: MixTarget): MixTarget {
    const k = targetKey(r)
    let v = r
    if (k === a) v = to
    else if (k === b) v = from
    return { channel_id: v.channel_id, model: v.model }
  }
  const { outside, backups, singles } = mixedLayout(pool)
  const independent = outside.filter(
    (r) => !backups.has(targetKey(r)) || singles.has(targetKey(r))
  )
  const betweenSingles = [a, b].every((k) =>
    independent.some((r) => targetKey(r) === k)
  )
  const slots = betweenSingles
    ? independent.map((r) => ({ ...r, weight: singles.get(targetKey(r)) ?? 1 }))
    : pool.mix_singles
  const positionOf = (r: MixTarget) =>
    pool.channels
      .find((ch) => ch.id === r.channel_id)
      ?.models.find((m) => m.name === r.model)?.mix_position
  const fromPos = positionOf(from),
    toPos = positionOf(to)
  return {
    ...pool,
    channels:
      fromPos === toPos
        ? pool.channels
        : pool.channels.map((ch) => ({
            ...ch,
            models: ch.models.map((m) => {
              const k = targetKey({ channel_id: ch.id, model: m.name })
              if (k === a) return { ...m, mix_position: toPos }
              if (k === b) return { ...m, mix_position: fromPos }
              return m
            }),
          })),
    mix_singles: slots?.map((r) => ({ ...exchanged(r), weight: r.weight })),
    mix_groups: pool.mix_groups?.map((g) => ({
      ...g,
      members: g.members.map((m) => ({
        ...exchanged(m),
        weight: m.weight,
        backup: m.backup && exchanged(m.backup),
      })),
    })),
  }
}

export type MixRename =
  | { from: number; to: number }
  | { channel: number; oldName: string; newName: string }
export function reconcileMixedPool(pool: Pool, replaced?: MixRename): Pool {
  if (!pool.mix_groups?.length && !pool.mix_singles?.length) return pool
  const actual = new Set(mixedTargets(pool).map(targetKey))
  function remap<T extends MixTarget>(ref: T): T | undefined {
    let next = ref
    if (replaced && 'from' in replaced && ref.channel_id === replaced.from) {
      next = { ...ref, channel_id: replaced.to }
    }
    if (
      replaced &&
      'channel' in replaced &&
      ref.channel_id === replaced.channel &&
      ref.model === replaced.oldName
    ) {
      next = { ...ref, model: replaced.newName }
    }
    return actual.has(targetKey(next)) ? next : undefined
  }
  const groups = pool.mix_groups
    ?.map((g) => ({
      ...g,
      members: g.members.flatMap((m) => {
        const member = remap(m)
        return member
          ? [{ ...member, backup: member.backup && remap(member.backup) }]
          : []
      }),
    }))
    .filter((g) => g.members.length)
  const singles = pool.mix_singles?.flatMap((s) => remap(s) ?? [])
  return {
    ...pool,
    mix_groups: groups?.length ? groups : undefined,
    mix_singles:
      pool.mix_groups?.length && !groups?.length ? undefined : singles,
  }
}
