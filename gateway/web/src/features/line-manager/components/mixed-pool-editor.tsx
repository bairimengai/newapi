import { Settings2, X, ArrowUp, ArrowDown } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  mixedLayout,
  mixedEntries,
  moveMixedEntry,
  type MixedEntry,
  mixedTargets,
  targetKey,
  swapMixTargets,
} from '../mixed-pool'
import type { MixTarget, MixGroup, Pool, NativeChannel } from '../types'
import { useMixTraffic } from '../use-mix-traffic'
import { ManagerPagination } from './manager-pagination'
import { ModelCapacity, NumberField } from './model-capacity'
import { ModelDragHandle } from './model-drag-handle'

function MixCandidateRow({
  name,
  model,
  channel,
  share,
  status,
  expanded,
  onToggle,
  actions,
  rank,
  highlighted,
  handle,
  children,
}: {
  name: string
  model: string
  channel: string
  share: string
  status?: string
  expanded: boolean
  onToggle?: () => void
  actions: ReactNode
  rank?: number
  highlighted?: boolean
  handle?: ReactNode
  children?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div
      data-model-rank={rank}
      className={`border-t px-2 py-1 ${highlighted ? 'bg-accent ring-primary ring-1 ring-inset' : ''}`}
    >
      <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
        {handle}
        <div className='min-w-0 grow basis-32 text-sm'>
          <div className='line-clamp-2 font-medium break-all' title={model}>
            {model}
          </div>
          <div
            className='text-muted-foreground truncate text-xs'
            title={channel}
          >
            {channel}
          </div>
        </div>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {share}
        </span>
        {actions}
        {onToggle && (
          <Button
            type='button'
            size='icon-sm'
            title={t('Settings')}
            variant='ghost'
            aria-expanded={expanded}
            aria-label={`${t('Settings')} · ${name}`}
            onClick={onToggle}
          >
            <Settings2 aria-hidden />
          </Button>
        )}
      </div>
      {status && (
        <p className='text-muted-foreground truncate text-xs' title={status}>
          {status}
        </p>
      )}
      {expanded && (
        <div className='bg-muted/30 space-y-2 rounded-sm px-2 py-2'>
          <p className='text-sm break-all'>{name}</p>
          {children}
        </div>
      )}
    </div>
  )
}

type Props = {
  pool: Pool
  lineID: string
  channels: NativeChannel[]
  onChange: (p: Pool) => void
  saveDraft?: () => void
  saving?: boolean
  renderStatus?: (
    ch: Pool['channels'][number],
    m: Pool['channels'][number]['models'][number]
  ) => ReactNode
  onRemove?: (id: number, name: string) => void
  blocked: (target: MixTarget) => boolean
}
export function MixedPoolEditor({
  pool,
  lineID,
  channels,
  saveDraft,
  saving,
  onChange,
  blocked,
  renderStatus,
  onRemove,
}: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const percent = (n: number, total: number) =>
    total > 0 ? `${formatNumber((100 * n) / total, locale)}%` : '—'
  const [picker, setPicker] = useState<{
    id?: string
    name: string
    keys: string[]
  } | null>(null)
  const layout = mixedLayout(pool)
  const { groups, singles, backups, outside, total } = layout
  const entries = mixedEntries(layout)
  const standby = outside.filter(
    (m) => backups.has(targetKey(m)) && !singles.has(targetKey(m))
  )
  const rows: MixedEntry[] = [
    ...entries,
    ...standby.map((single) => ({ single })),
  ]
  const position = (index: number) => `${t('Position')} ${index + 1}`
  const [over, setOver] = useState<number>()
  function moveTo(from: number, index: number) {
    if (!entries[from] || !entries[index] || from === index) return
    onChange(moveMixedEntry(pool, entries, from, index))
    setSearch('')
    setPage(Math.floor(index / size) + 1)
  }
  const ordered = pool.mix_ordered ?? true
  const active = groups.length > 0 || !!pool.mix_singles?.length
  const data = useMixTraffic(lineID, pool.alias, active)
  const [editing, setEditing] = useState('')
  const [memberKey, setMemberKey] = useState('')
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(1)
  const size = 6
  const query = search.trim().toLowerCase()
  const filtered = rows.filter((entry) =>
    'group' in entry
      ? entry.group.id.toLowerCase().includes(query) ||
        entry.group.members.some((m) => label(m).toLowerCase().includes(query))
      : label(entry.single).toLowerCase().includes(query)
  )
  const currentPage = Math.min(
    page,
    Math.max(1, Math.ceil(filtered.length / size))
  )
  const toggle = (key: string) =>
    setEditing((current) => (current === key ? '' : key))
  function rowStatus(m: MixTarget, backup?: MixTarget) {
    if (blocked(m)) {
      return backup && !blocked(backup)
        ? `${t('Taking over')} · ${label(backup)}`
        : t('Not available')
    }
    const live = data?.models.find(
      (v) => v.channel_id === m.channel_id && v.model === m.model
    )
    if (live?.inflight) {
      return `${t('In flight')} ${live.inflight}${live.effective_limit ? ` / ${live.effective_limit}` : ''}`
    }
    return undefined
  }
  const targets = mixedTargets(pool)
  function label(m: MixTarget) {
    const name =
      channels.find((c) => c.id === m.channel_id)?.name ?? `#${m.channel_id}`
    return `${name} / ${m.model}`
  }
  function channelText(m: MixTarget) {
    return `#${m.channel_id} ${channels.find((c) => c.id === m.channel_id)?.name ?? t('Missing channel')}`
  }
  const [swapFrom, setSwapFrom] = useState<MixTarget | null>(null)
  function actions(m: MixTarget) {
    const ch = pool.channels.find((c) => c.id === m.channel_id)
    const model = ch?.models.find((v) => v.name === m.model)
    return (
      <>
        {ch && model && renderStatus?.(ch, model)}
        <Switch
          aria-label={`${t('Model enabled')} · ${label(m)}`}
          checked={!!model?.enabled}
          onCheckedChange={(enabled) =>
            onChange({
              ...pool,
              channels: pool.channels.map((c) =>
                c.id === m.channel_id
                  ? {
                      ...c,
                      models: c.models.map((v) =>
                        v.name === m.model ? { ...v, enabled } : v
                      ),
                    }
                  : c
              ),
            })
          }
        />
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={targets.length < 2}
          aria-label={`${t('Swap positions')} · ${label(m)}`}
          onClick={() => setSwapFrom(m)}
        >
          {t('Swap positions')}
        </Button>
        {onRemove && (
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            aria-label={`${t('Remove model')} · ${label(m)}`}
            onClick={() => onRemove(m.channel_id, m.model)}
          >
            <X />
          </Button>
        )}
      </>
    )
  }
  function changeGroup(g: MixGroup) {
    onChange({
      ...pool,
      mix_groups: groups.map((v) => (v.id === g.id ? g : v)),
    })
  }
  function setSingle(m: MixTarget, w?: number) {
    const slots = pool.mix_singles ?? []
    const k = targetKey(m)
    let next = slots.filter((v) => targetKey(v) !== k)
    if (w !== undefined) {
      next =
        next.length === slots.length
          ? [...slots, { ...m, weight: w }]
          : slots.map((v) => (targetKey(v) === k ? { ...v, weight: w } : v))
    }
    onChange({ ...pool, mix_singles: next })
  }
  function start(g?: MixGroup) {
    let n = groups.length + 1
    while (groups.some((v) => v.id === `${t('Mix group')} ${n}`)) n++
    setPicker({
      id: g?.id,
      name: g?.id ?? `${t('Mix group')} ${n}`,
      keys: g?.members.map(targetKey) ?? [],
    })
  }
  const choices = picker
    ? targets.filter(
        (m) =>
          !backups.has(targetKey(m)) &&
          !groups.some(
            (g) =>
              g.id !== picker.id &&
              g.members.some((v) => targetKey(v) === targetKey(m))
          )
      )
    : []
  const canApplyPicker =
    !!picker &&
    !!picker.keys.length &&
    !!picker.name.trim() &&
    !groups.some((g) => g.id !== picker.id && g.id === picker.name.trim())
  function applyPicker() {
    if (!picker) return
    const old = groups.find((g) => g.id === picker.id)
    const group = {
      ...old,
      id: picker.name.trim(),
      weight: old?.weight ?? 1,
      members: [
        ...(old?.members ?? []).filter((m) =>
          picker.keys.includes(targetKey(m))
        ),
        ...choices
          .filter(
            (m) =>
              picker.keys.includes(targetKey(m)) &&
              !old?.members.some((v) => targetKey(v) === targetKey(m))
          )
          .map((m) => ({ ...m, weight: 1 })),
      ],
    }
    if (
      !group.id ||
      !group.members.length ||
      groups.some((g) => g !== old && g.id === group.id)
    ) {
      return
    }
    onChange({
      ...pool,
      mix_groups: old
        ? groups.map((g) => (g === old ? group : g))
        : [...groups, group],
      mix_singles: pool.mix_singles?.filter(
        (v) => !group.members.some((m) => targetKey(m) === targetKey(v))
      ),
    })
    setPicker(null)
  }

  return (
    <div data-rank-list className='min-w-0 space-y-2 px-4 py-2'>
      <Button
        type='button'
        size='sm'
        variant='outline'
        disabled={
          (!picker && !outside.some((m) => !backups.has(targetKey(m)))) ||
          !targets.length
        }
        onClick={() => start()}
      >
        {t('Create mix group')}
      </Button>
      {active && (
        <label className='ms-2 inline-flex flex-wrap items-center gap-2 text-sm'>
          {t('Entry scheduling')}
          <NativeSelect
            value={ordered ? 'ordered' : 'weighted'}
            onChange={(e) =>
              onChange({ ...pool, mix_ordered: e.target.value === 'ordered' })
            }
          >
            <NativeSelectOption value='ordered'>
              {t('Ordered fallback')}
            </NativeSelectOption>
            <NativeSelectOption value='weighted'>
              {t('Split by share')}
            </NativeSelectOption>
          </NativeSelect>
        </label>
      )}
      {swapFrom && (
        <SwapModelDialog
          from={swapFrom}
          targets={targets}
          label={label}
          onClose={() => setSwapFrom(null)}
          onPick={(to) => {
            onChange(swapMixTargets(pool, swapFrom, to))
            setSwapFrom(null)
            setEditing('')
          }}
        />
      )}
      {picker && (
        <fieldset disabled={saving} className='space-y-2 rounded-md border p-2'>
          <Input
            aria-label={t('Group name')}
            value={picker.name}
            onChange={(e) => setPicker({ ...picker, name: e.target.value })}
          />
          <div className='max-h-56 space-y-1 overflow-y-auto'>
            {choices.map((m) => {
              const key = targetKey(m)
              return (
                <label className='flex items-center gap-2 text-sm' key={key}>
                  <Checkbox
                    checked={picker.keys.includes(key)}
                    onCheckedChange={(on) =>
                      setPicker({
                        ...picker,
                        keys: on
                          ? [...picker.keys, key]
                          : picker.keys.filter((v) => v !== key),
                      })
                    }
                  />
                  <span className='min-w-0 break-all'>{label(m)}</span>
                </label>
              )
            })}
          </div>
          <div className='flex flex-wrap gap-2'>
            {saveDraft && (
              <Button
                type='button'
                size='sm'
                disabled={!canApplyPicker || saving}
                onClick={() => {
                  applyPicker()
                  saveDraft()
                }}
              >
                {t('Save changes')}
              </Button>
            )}
            <Button
              type='button'
              size='sm'
              disabled={!canApplyPicker}
              variant={saveDraft ? 'outline' : 'default'}
              onClick={applyPicker}
            >
              {t('Apply to draft')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='ghost'
              onClick={() => setPicker(null)}
            >
              {t('Cancel')}
            </Button>
          </div>
        </fieldset>
      )}
      {active && rows.length > size && (
        <Input
          className='max-w-sm'
          value={search}
          onChange={(e) => {
            setSearch(e.target.value)
            setPage(1)
          }}
          aria-label={t('Search models')}
          placeholder={t('Search models')}
        />
      )}
      {active && filtered.length === 0 && (
        <p className='p-2 text-sm'>{t('No results found')}</p>
      )}
      {active &&
        filtered
          .slice((currentPage - 1) * size, currentPage * size)
          .map((entry) => {
            if ('single' in entry) {
              return renderSingle(entry.single, rows.indexOf(entry))
            }
            const g = entry.group
            const index = entries.indexOf(entry)
            const live = data?.groups?.find((x) => x.id === g.id)
            const sum = g.members.reduce((a, m) => a + m.weight, 0)
            const settingsKey = JSON.stringify([g.id])
            const configuring = editing === settingsKey
            const selected =
              g.members.find((m) => targetKey(m) === memberKey) ?? g.members[0]
            const memberIndex = g.members.indexOf(selected)
            function patch(change: Partial<typeof selected>) {
              changeGroup({
                ...g,
                members: g.members.map((v) =>
                  v === selected ? { ...v, ...change } : v
                ),
              })
            }
            return (
              <details
                key={settingsKey}
                data-model-rank={index}
                open
                className={`border-primary/25 min-w-0 overflow-hidden rounded-md border ${over === index ? 'ring-primary ring-1' : ''}`}
              >
                <summary className='bg-primary/5 marker:text-muted-foreground cursor-pointer px-2 py-1.5 text-sm'>
                  <span className='inline-flex max-w-[calc(100%-1.5rem)] flex-wrap items-center gap-x-3 align-middle'>
                    <strong className='break-all'>{g.id}</strong>
                    <span className='text-muted-foreground text-xs'>
                      {position(index)} · {g.members.length} {t('Candidates')}
                      {!ordered &&
                        ` · ${t('Entry share')} ${percent(g.weight, total)}`}
                    </span>
                    {!!live?.inflight && (
                      <span className='text-xs'>
                        {t('In flight')} {live.inflight}
                      </span>
                    )}
                    {!!live?.queued && (
                      <span className='text-xs'>
                        {t('Queued')} {live.queued}
                      </span>
                    )}
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      aria-expanded={configuring}
                      onClick={(e) => {
                        e.preventDefault()
                        const details = e.currentTarget.closest('details')
                        if (details) details.open = true
                        toggle(settingsKey)
                      }}
                    >
                      <Settings2 aria-hidden />
                      {t('Group settings')}
                    </Button>
                  </span>
                </summary>
                {configuring && (
                  <div className='bg-muted/30 space-y-2 border-t p-2'>
                    <div className='flex flex-wrap items-center gap-2'>
                      {!ordered && total !== g.weight && (
                        <NumberField
                          label={t('Entry weight')}
                          value={g.weight}
                          onChange={(weight) => changeGroup({ ...g, weight })}
                        />
                      )}
                      {positionControls(index)}
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={() => start(g)}
                      >
                        {t('Edit members')}
                      </Button>
                      <Button
                        type='button'
                        variant='ghost'
                        size='sm'
                        onClick={() => {
                          const rest = groups.filter((x) => x !== g)
                          onChange({
                            ...pool,
                            mix_groups: rest.length ? rest : undefined,
                            mix_ordered: rest.length
                              ? pool.mix_ordered
                              : undefined,
                            mix_singles: rest.length
                              ? pool.mix_singles
                              : undefined,
                          })
                        }}
                      >
                        {t('Dissolve group')}
                      </Button>
                    </div>
                    {selected && (
                      <div className='flex flex-wrap items-center gap-2 border-t pt-2'>
                        <label className='max-w-full min-w-0 text-xs'>
                          {t('Model')}
                          <NativeSelect
                            className='w-full max-w-72'
                            value={targetKey(selected)}
                            onChange={(e) => setMemberKey(e.target.value)}
                          >
                            {g.members.map((m) => (
                              <NativeSelectOption
                                key={targetKey(m)}
                                value={targetKey(m)}
                              >
                                {label(m)}
                              </NativeSelectOption>
                            ))}
                          </NativeSelect>
                        </label>
                        <Button
                          type='button'
                          size='icon-sm'
                          variant='outline'
                          disabled={memberIndex <= 0}
                          aria-label={t('Move model up')}
                          title={t('Move model up')}
                          onClick={() => {
                            setMemberKey(targetKey(selected))
                            onChange(
                              swapMixTargets(
                                pool,
                                selected,
                                g.members[memberIndex - 1]
                              )
                            )
                          }}
                        >
                          <ArrowUp />
                        </Button>
                        <Button
                          type='button'
                          size='icon-sm'
                          variant='outline'
                          disabled={memberIndex >= g.members.length - 1}
                          aria-label={t('Move model down')}
                          title={t('Move model down')}
                          onClick={() => {
                            setMemberKey(targetKey(selected))
                            onChange(
                              swapMixTargets(
                                pool,
                                selected,
                                g.members[memberIndex + 1]
                              )
                            )
                          }}
                        >
                          <ArrowDown />
                        </Button>
                        <NumberField
                          label={t('Member weight')}
                          value={selected.weight}
                          onChange={(weight) => patch({ weight })}
                        />
                        <ModelCapacity
                          pool={pool}
                          target={selected}
                          data={data}
                          onChange={onChange}
                        />
                        <label className='max-w-full min-w-0 text-xs'>
                          {t('Designated backup')}
                          <NativeSelect
                            className='w-full max-w-72'
                            value={
                              selected.backup ? targetKey(selected.backup) : ''
                            }
                            onChange={(e) =>
                              patch({
                                backup: outside.find(
                                  (v) => targetKey(v) === e.target.value
                                ),
                              })
                            }
                          >
                            <NativeSelectOption value=''>
                              {t('None')}
                            </NativeSelectOption>
                            {outside.map((v) => (
                              <NativeSelectOption
                                key={targetKey(v)}
                                value={targetKey(v)}
                              >
                                {label(v)}
                              </NativeSelectOption>
                            ))}
                          </NativeSelect>
                        </label>
                      </div>
                    )}
                  </div>
                )}
                <div className='max-h-[55dvh] overflow-y-auto'>
                  {g.members.map((m) => (
                    <MixCandidateRow
                      key={targetKey(m)}
                      name={label(m)}
                      model={m.model}
                      channel={channelText(m)}
                      actions={actions(m)}
                      share={`${t('Group share')} ${percent(m.weight, sum)}`}
                      status={rowStatus(m, m.backup)}
                      expanded={false}
                    />
                  ))}
                </div>
              </details>
            )
          })}
      {active && filtered.length > size && (
        <ManagerPagination
          label='Entry scheduling'
          page={currentPage}
          total={filtered.length}
          pageSize={size}
          onPage={setPage}
        />
      )}
    </div>
  )
  function positionControls(index: number) {
    if (entries.length < 2) return null
    return (
      <>
        <label className='flex max-w-full min-w-0 items-center gap-1 text-xs'>
          {t('Move to position')}
          <NativeSelect
            className='max-w-60'
            value={index}
            onChange={(e) => moveTo(index, Number(e.target.value))}
          >
            <NativeSelectOption value={0}>1 · {t('First')}</NativeSelectOption>
            {entries
              .filter((_, i) => i !== index)
              .map((e, i) => {
                const name = 'group' in e ? e.group.id : label(e.single)
                const key =
                  'group' in e
                    ? JSON.stringify([e.group.id])
                    : targetKey(e.single)
                return (
                  <NativeSelectOption key={key} value={i + 1}>
                    {i + 2} · {t('After {{name}}', { name })}
                  </NativeSelectOption>
                )
              })}
          </NativeSelect>
        </label>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={index === entries.length - 1}
          onClick={() => moveTo(index, entries.length - 1)}
        >
          {t('Move to bottom')}
        </Button>
      </>
    )
  }
  function renderSingle(m: MixTarget, index: number) {
    const key = targetKey(m)
    const backup = backups.has(key)
    const standalone = !backup || singles.has(key)
    const w = singles.get(key) ?? 1
    return (
      <MixCandidateRow
        key={key}
        actions={actions(m)}
        rank={standalone ? index : undefined}
        highlighted={standalone && over === index}
        handle={
          standalone && (
            <ModelDragHandle
              label={label(m)}
              previous={index - 1}
              next={index + 1}
              disabled={entries.length < 2}
              onHover={setOver}
              onMove={(to) => moveTo(index, to)}
            />
          )
        }
        name={label(m)}
        model={m.model}
        channel={channelText(m)}
        share={
          standalone
            ? [
                position(index),
                ...(!ordered
                  ? [`${t('Entry share')} ${percent(w, total)}`]
                  : []),
              ].join(' · ')
            : t('Backup only')
        }
        status={rowStatus(m)}
        expanded={editing === key}
        onToggle={() => toggle(key)}
      >
        {standalone && (
          <div className='flex flex-wrap items-center gap-2'>
            {positionControls(index)}
          </div>
        )}
        {backup && (
          <label className='flex items-center gap-2 text-xs'>
            <Checkbox
              checked={standalone}
              onCheckedChange={(on) => setSingle(m, on ? 1 : undefined)}
            />
            {t('Also receive independent traffic')}
          </label>
        )}
        {standalone && !ordered && (
          <NumberField
            value={w}
            label={t('Entry weight')}
            onChange={(v) => setSingle(m, v)}
          />
        )}

        <ModelCapacity pool={pool} target={m} data={data} onChange={onChange} />
      </MixCandidateRow>
    )
  }
}

function SwapModelDialog({
  from,
  targets,
  label,
  onClose,
  onPick,
}: {
  from: MixTarget
  targets: MixTarget[]
  label: (m: MixTarget) => string
  onClose: () => void
  onPick: (m: MixTarget) => void
}) {
  const { t } = useTranslation()
  const [q, setQ] = useState('')
  const matches = targets.filter(
    (m) =>
      targetKey(m) !== targetKey(from) &&
      label(m).toLowerCase().includes(q.trim().toLowerCase())
  )
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('Swap positions')}</DialogTitle>
          <DialogDescription className='break-all'>
            {label(from)} ·{' '}
            {t('Select a model to exchange routing positions and shares.')}
          </DialogDescription>
        </DialogHeader>
        <Input
          aria-label={t('Search models')}
          placeholder={t('Search models')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        <div className='max-h-[45dvh] divide-y overflow-y-auto'>
          {matches.map((m) => (
            <button
              type='button'
              className='hover:bg-muted block w-full px-2 py-2 text-start text-sm break-all'
              key={targetKey(m)}
              onClick={() => onPick(m)}
            >
              {label(m)}
            </button>
          ))}
          {!matches.length && <p>{t('No results found')}</p>}
        </div>
      </DialogContent>
    </Dialog>
  )
}
