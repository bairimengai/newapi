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
import { useState, type ReactNode } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { Target } from '../operations-policy'
import type { Config } from '../types'

const parts = ['quality', 'health', 'recovery'] as const
type Part = (typeof parts)[number]
type Policy = Pick<Config, Part>
type Row = NonNullable<NonNullable<Config['policies']>['overrides']>[number]

function identity(target: Target) {
  return JSON.stringify([
    target.scope,
    target.line_id,
    target.alias,
    target.channel_id,
    target.model,
  ])
}

export function PolicyWorkspace({
  fields,
}: {
  fields: (prefix: string, value: Policy[Part]) => ReactNode
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const cfg = useWatch({ control: form.control }) as Config
  const [lineId, setLine] = useState('')
  const [alias, setAlias] = useState('')
  const [candidate, setCandidate] = useState('')
  const [part, setPart] = useState<Part>('quality')
  const [name, setName] = useState('')
  const [chosen, setChosen] = useState('')
  const [marked, setMarked] = useState<string[]>([])
  const [notice, setNotice] = useState('')
  const lines = cfg.routing.lines
  const line = lines.find((l) => l.id === lineId) ?? lines[0]
  if (!line) return <p>{t('No lines configured')}</p>
  const pool = line.pools.find((p) => p.alias === alias)
  const base: Target = { scope: 'line', line_id: line.id }
  const entry: Target | undefined = pool && {
    ...base,
    scope: 'alias',
    alias: pool.alias,
  }
  const models: Target[] =
    pool?.channels.flatMap((c) =>
      c.models.map((m) => ({
        ...base,
        scope: 'candidate' as const,
        alias: pool.alias,
        channel_id: c.id,
        model: m.name,
      }))
    ) ?? []
  const target = models.find((m) => identity(m) === candidate) ?? entry ?? base
  const rows = cfg.policies?.overrides ?? []
  const find = (target: Target) =>
    rows.find((r) => identity(r) === identity(target))
  const idx = rows.findIndex((r) => identity(r) === identity(target))
  const own = rows[idx]
  const ancestors = [base, ...(entry ? [entry] : []), target].filter(
    (v, i, a) => a.findIndex((x) => identity(x) === identity(v)) === i
  )
  const source = (section: Part) =>
    [...ancestors].reverse().find((v) => find(v)?.[section])
  function effective<K extends Part>(section: K): Config[K] {
    const from = source(section)
    const inherited: Partial<Policy> | undefined = from && find(from)
    return inherited?.[section] ?? cfg[section]
  }
  const templates = cfg.policies?.templates ?? []
  const selected = templates.find((p) => p.name === chosen)
  const entries: Target[] = lines.flatMap((l) =>
    l.pools.map((p) => ({ scope: 'alias', line_id: l.id, alias: p.alias }))
  )
  const batch = entries.filter((v) => marked.includes(identity(v)))
  function write(patch: Partial<NonNullable<Config['policies']>>) {
    form.setValue(
      'policies',
      { enabled: cfg.policies?.enabled ?? true, ...cfg.policies, ...patch },
      { shouldDirty: true }
    )
  }
  function replaceRows(
    targets: Target[],
    make: (target: Target, old?: Row) => Row | undefined
  ) {
    const keys = new Set(targets.map(identity))
    const next = rows.filter((r) => !keys.has(identity(r)))
    for (const item of targets) {
      const row = make(item, find(item))
      if (row && parts.some((k) => row[k])) next.push(row)
    }
    write({ overrides: next.filter((row) => parts.some((k) => row[k])) })
  }
  function save() {
    const title = name.trim()
    if (
      !title ||
      templates.some((p) => p.name === title) ||
      templates.length >= 100
    ) {
      setNotice(t('Enter a unique template name (up to 100 templates).'))
      return
    }
    const policy = structuredClone({
      quality: effective('quality'),
      health: effective('health'),
      recovery: effective('recovery'),
    })
    write({ templates: [...templates, { name: title, policy }] })
    setChosen(title)
    setName('')
    setNotice(t('Template saved to draft'))
  }
  function apply(targets: Target[]) {
    if (!selected || !targets.length) return
    replaceRows(targets, (v, old) => ({
      ...old,
      ...v,
      ...structuredClone(selected.policy),
      ...(v.scope !== 'candidate'
        ? { candidate_health_only: true }
        : {}),
    }))
    setNotice(`${t('Template applied to draft')} · ${targets.length}`)
  }
  const from = source(part)
  const sourceLabel = from
    ? [t(from.scope), from.model || from.alias || from.line_id].join(' · ')
    : t('Global defaults')
  return (
    <div className='space-y-4'>
      <div className='bg-muted/20 space-y-3 rounded-xl border p-4'>
        <label className='flex flex-wrap items-center gap-2'>
          {t('line')}
          <NativeSelect
            value={line.id}
            onChange={(e) => {
              setLine(e.target.value)
              setAlias('')
              setCandidate('')
              setNotice('')
            }}
          >
            {lines.map((l) => (
              <NativeSelectOption key={l.id} value={l.id}>
                {l.id}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        <div
          className='flex flex-wrap gap-2'
          role='group'
          aria-label={t('Group entries')}
        >
          <Button
            type='button'
            variant={!entry ? 'default' : 'outline'}
            aria-pressed={!entry}
            onClick={() => {
              setAlias('')
              setCandidate('')
            }}
          >
            {t('Line defaults')}
          </Button>
          {line.pools.map((p) => (
            <Button
              type='button'
              key={p.alias}
              variant={alias === p.alias ? 'default' : 'outline'}
              aria-pressed={alias === p.alias}
              onClick={() => {
                setAlias(p.alias)
                setCandidate('')
                setNotice('')
              }}
            >
              {p.alias}
            </Button>
          ))}
        </div>
      </div>
      <div className='space-y-4 rounded-xl border p-4'>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <h4 className='font-semibold break-all'>
            {[line.id, pool?.alias, target.model].filter(Boolean).join(' / ')}
          </h4>
          {entry && (
            <label className='flex flex-wrap items-center gap-2'>
              {t('Configuration target')}
              <NativeSelect
                value={target.scope === 'candidate' ? identity(target) : ''}
                onChange={(e) => {
                  setCandidate(e.target.value)
                  setNotice('')
                }}
              >
                <NativeSelectOption value=''>
                  {t('Entry defaults')}
                </NativeSelectOption>
                {models.map((v) => (
                  <NativeSelectOption key={identity(v)} value={identity(v)}>
                    #{v.channel_id} / {v.model}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </label>
          )}
        </div>
        <div className='flex flex-wrap gap-2'>
          {parts.map((k) => (
            <Button
              type='button'
              key={k}
              variant={part === k ? 'secondary' : 'ghost'}
              aria-pressed={part === k}
              onClick={() => setPart(k)}
            >
              {t(k)}
            </Button>
          ))}
        </div>
        <div className='flex flex-wrap items-center gap-3'>
          <span className='text-sm'>
            {t(own?.[part] ? 'Explicit override' : 'Inherited')} · {sourceLabel}
          </span>
          <Button
            type='button'
            variant='outline'
            onClick={() =>
              replaceRows([target], (v, old) => {
                const next = { ...v, ...old }
                if (old?.[part]) {
                  delete next[part]
                  if (part === 'health') delete next.candidate_health_only
                } else {
                  if (part === 'health' && v.scope !== 'candidate') {
                    next.candidate_health_only = true
                  }
                  Object.assign(next, {
                    [part]: structuredClone(effective(part)),
                  })
                }
                return next
              })
            }
          >
            {t(own?.[part] ? 'Use inherited policy' : 'Customize rule')}
          </Button>
          <Button
            type='button'
            variant='ghost'
            disabled={!own}
            onClick={() => replaceRows([target], () => undefined)}
          >
            {t('Restore defaults')}
          </Button>
        </div>
        {!own?.[part] && (
          <div className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-2 text-sm'>
            {part === 'quality' && (
              <span>
                {t('Minimum output tokens')} ·{' '}
                {effective('quality').min_output_tokens}
              </span>
            )}
            {part === 'health' && (
              <>
                <span>
                  {t('Minimum samples')} · {effective('health').min_samples}
                </span>
                <span>
                  {t('Sample window (seconds)')} ·{' '}
                  {effective('health').window_seconds}
                </span>
                <span>
                  {t('Automatic action')} · {t(effective('health').action)}
                </span>
              </>
            )}
            {part === 'recovery' && (
              <>
                <span>
                  {t('Enable scheduled recovery')} ·{' '}
                  {t(effective('recovery').enabled ? 'Enabled' : 'Disabled')}
                </span>
                <span>
                  {t('Probe interval (seconds)')} ·{' '}
                  {effective('recovery').interval_seconds}
                </span>
              </>
            )}
          </div>
        )}
        {own?.[part] && fields(`policies.overrides.${idx}.${part}`, own[part])}
      </div>
      <div className='space-y-3 rounded-xl border p-4'>
        <h4 className='font-semibold'>{t('Health rule templates')}</h4>
        <div className='flex flex-wrap gap-2'>
          <Input
            className='w-auto'
            aria-label={t('Template name')}
            placeholder={t('Template name')}
            maxLength={80}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Button
            type='button'
            variant='outline'
            disabled={!name.trim()}
            onClick={save}
          >
            {t('Save effective rules as template')}
          </Button>
        </div>
        <div className='flex flex-wrap gap-2'>
          <NativeSelect
            aria-label={t('Health rule templates')}
            value={chosen}
            onChange={(e) => setChosen(e.target.value)}
          >
            <NativeSelectOption value=''>
              {t('Select a template')}
            </NativeSelectOption>
            {templates.map((p) => (
              <NativeSelectOption key={p.name} value={p.name}>
                {p.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Button
            type='button'
            disabled={!selected}
            onClick={() => apply([target])}
          >
            {t('Apply to current target')}
          </Button>
        </div>
        <details>
          <summary className='cursor-pointer text-sm'>
            {t('Apply to multiple entries')} · {batch.length}
          </summary>
          <div className='mt-3 space-y-2'>
            {lines.map((l) => (
              <fieldset key={l.id} className='flex flex-wrap gap-2'>
                <legend className='text-muted-foreground text-xs'>
                  {l.id}
                </legend>
                {l.pools.map((p) => {
                  const key = identity({
                    scope: 'alias',
                    line_id: l.id,
                    alias: p.alias,
                  })
                  return (
                    <label
                      key={key}
                      className='flex items-center gap-2 rounded-full border px-3 py-1'
                    >
                      <input
                        type='checkbox'
                        checked={marked.includes(key)}
                        onChange={(e) =>
                          setMarked(
                            e.target.checked
                              ? [...marked, key]
                              : marked.filter((k) => k !== key)
                          )
                        }
                      />
                      {p.alias}
                    </label>
                  )
                })}
              </fieldset>
            ))}
            <Button
              type='button'
              disabled={!selected || !batch.length}
              onClick={() => apply(batch)}
            >
              {t('Apply to selected entries')} ({batch.length})
            </Button>
          </div>
        </details>
        {notice && (
          <p role='status' className='text-muted-foreground text-sm'>
            {notice}
          </p>
        )}
      </div>
    </div>
  )
}
