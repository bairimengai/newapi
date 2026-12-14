import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { v4 as uuid } from 'uuid'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getStates, publishConfig, readManager } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import {
  healthFor,
  policyFor,
  switchCandidate,
  type Target,
} from '../operations-policy'
import { getProbeAttempts, mutateProbe } from '../probes-api'
import { orderedModels, withModelOrder } from '../quick-config'
import type {
  CandidateEdit,
  Config,
  ConfigRevision,
  HealthState,
  NativeChannel,
  Pool,
} from '../types'
import { ManagerPagination } from './manager-pagination'
import { OperationsPolicyForm } from './operations-policy-form'

const candidatesPerPage = 6

type Props = {
  selected?: { line: string; alias: string }
  page: number
  onPage: (page: number) => void
  query: string
  anomalies: boolean
  onFilters: (q: string, abnormal: boolean) => void
  snapshot: ConfigRevision
  channels: NativeChannel[]
  onSaved: (s: ConfigRevision) => void
}
type Command = {
  config: Config
  note: string
  quick?: boolean
  edits?: CandidateEdit[]
}
type Apply = (
  cfg: Config,
  note: string,
  quick?: boolean,
  edits?: CandidateEdit[]
) => void

export function ModelOperations({
  snapshot,
  channels,
  onSaved,
  selected,
  page: overviewPage,
  onPage,
  query,
  anomalies,
  onFilters,
}: Props) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [expandedPool, setExpandedPool] = useState<string | null>(null)
  const [candidateQuery, setCandidateQuery] = useState(query)
  const search = (selected ? candidateQuery : query).trim().toLowerCase()

  const [pending, setPending] = useState<{
    command: Command
    revision: number
  } | null>(null)
  const [message, setMessage] = useState('')
  const [globalPolicy, setGlobalPolicy] = useState(false)
  const states = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    refetchInterval: 15000,
  })
  const publish = useMutation({
    mutationFn: ({
      command,
      revision,
    }: {
      command: Command
      revision: number
    }) =>
      publishConfig({
        config: command.config,
        expected_revision: revision,
        note: command.note,
        quick_enable: command.quick,
        candidate_edits: command.edits,
      }),
    onSuccess: (s, req) => {
      onSaved(s)
      setPending(null)
      setMessage(`${req.command.note} · ${t('Applied')}`)
      void client.invalidateQueries({ queryKey: ['line-manager', 'states'] })
    },
  })
  const cfg = snapshot.config
  const propose: Apply = (config, note, quick, edits) => {
    setMessage('')
    publish.reset()
    setPending({
      command: { config, note, quick, edits },
      revision: snapshot.revision,
    })
  }
  const activeChannels = channels.filter((c) => c.status === 1).length
  const pools = cfg.routing.lines
    .flatMap((line) => line.pools.map((pool) => ({ line, pool })))
    .filter(({ line, pool }) => {
      if (selected) {
        return selected.line === line.id && selected.alias === pool.alias
      }
      return (
        !search ||
        [line.id, pool.alias].some((name) =>
          name.toLowerCase().includes(search)
        ) ||
        pool.channels.some((c) =>
          [
            channels.find((native) => native.id === c.id)?.name ?? `#${c.id}`,
            ...c.models.map((m) => m.name),
          ].some((name) => name.toLowerCase().includes(search))
        )
      )
    })
  const overviewSize = 8
  const page = Math.min(
    overviewPage,
    Math.max(1, Math.ceil(pools.length / overviewSize))
  )
  const visible =
    selected || anomalies
      ? pools
      : pools.slice((page - 1) * overviewSize, page * overviewSize)
  return (
    <section className='space-y-3' aria-label={t('Model operations')}>
      {!selected && (
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            variant='outline'
            onClick={() =>
              propose(
                {
                  ...cfg,
                  automatic_probes_paused: !cfg.automatic_probes_paused,
                },
                t(
                  cfg.automatic_probes_paused
                    ? 'Resume automatic probes'
                    : 'Pause automatic probes'
                )
              )
            }
          >
            {t(
              cfg.automatic_probes_paused
                ? 'Resume automatic probes'
                : 'Pause automatic probes'
            )}
          </Button>
          <Button
            variant='outline'
            onClick={() =>
              propose(
                { ...cfg, maintenance: !cfg.maintenance },
                `${t(
                  cfg.maintenance
                    ? 'End site maintenance'
                    : 'Start site maintenance'
                )} · ${t('Enabled channels')} ${activeChannels}/${
                  channels.length
                }`
              )
            }
          >
            {t(
              cfg.maintenance
                ? 'End site maintenance'
                : 'Start site maintenance'
            )}
          </Button>
          <Button
            variant='outline'
            aria-expanded={globalPolicy}
            onClick={() => setGlobalPolicy(!globalPolicy)}
          >
            {t('All models')} · {t('Policy settings')}
          </Button>
        </div>
      )}
      {cfg.maintenance && <Badge>{t('Site maintenance active')}</Badge>}{' '}
      {cfg.automatic_probes_paused && (
        <Badge variant='outline'>{t('Automatic probes paused')}</Badge>
      )}
      {globalPolicy && (
        <OperationsPolicyForm
          key={snapshot.revision}
          config={cfg}
          onApply={propose}
          disabled={publish.isPending}
        />
      )}
      <div className='flex flex-wrap items-center gap-3'>
        <Input
          className='max-w-sm'
          aria-label={t('Search models')}
          placeholder={t('Search models')}
          value={selected ? candidateQuery : query}
          onChange={(e) => {
            if (selected) setCandidateQuery(e.target.value)
            else onFilters(e.target.value, anomalies)
          }}
        />
        {!selected && (
          <label>
            <input
              type='checkbox'
              checked={anomalies}
              onChange={(e) => onFilters(query, e.target.checked)}
            />{' '}
            {t('Only anomalies')}
          </label>
        )}
      </div>
      {states.isError && <p role='alert'>{t('Health unavailable')}</p>}
      <div className='min-w-0 space-y-2 [&:not(:has(article))>p]:block'>
        <p className='text-muted-foreground hidden p-3 text-sm'>
          {t('No results found')}
        </p>
        {visible.map(({ line, pool }) => (
          <PoolOperations
            key={JSON.stringify([line.id, pool.alias])}
            snapshot={snapshot}
            channels={channels}
            lineID={line.id}
            lineEnabled={line.enabled}
            pool={pool}
            states={states.data}
            onlyAnomalies={!selected && anomalies}
            detail={!!selected}
            expanded={
              !!selected ||
              expandedPool === JSON.stringify([line.id, pool.alias])
            }
            onToggle={() => {
              const key = JSON.stringify([line.id, pool.alias])
              setExpandedPool((current) => (current === key ? null : key))
            }}
            search={search}
            apply={propose}
          />
        ))}
      </div>
      {!selected && !anomalies && pools.length > overviewSize && (
        <ManagerPagination
          page={page}
          total={pools.length}
          pageSize={overviewSize}
          onPage={onPage}
          label='Model operations'
        />
      )}
      {pending && (
        <div
          role='dialog'
          aria-label={t('Apply')}
          className='bg-background sticky bottom-2 z-10 flex flex-wrap items-center gap-3 rounded-lg border p-3 shadow-md'
        >
          <strong className='break-all'>{pending.command.note}</strong>
          <Button
            disabled={publish.isPending}
            onClick={() => publish.mutate(pending)}
          >
            {t('Apply')}
          </Button>
          <Button
            variant='outline'
            disabled={publish.isPending}
            onClick={() => {
              publish.reset()
              setPending(null)
            }}
          >
            {t('Cancel')}
          </Button>
          {publish.isError && (
            <p role='alert'>
              {diagnosticLabel(t, getServerErrorMessage(publish.error))}
            </p>
          )}
        </div>
      )}
      {message && (
        <p role='status' className='text-sm'>
          {message}
        </p>
      )}
    </section>
  )
}

function PoolOperations({
  snapshot,
  channels,
  lineID,
  lineEnabled,
  pool,
  states,
  onlyAnomalies,
  detail,
  expanded,
  onToggle,
  search,
  apply,
}: {
  snapshot: ConfigRevision
  channels: NativeChannel[]
  lineID: string
  lineEnabled: boolean
  pool: Pool
  states?: HealthState[]
  onlyAnomalies: boolean
  detail: boolean
  expanded: boolean
  onToggle: () => void
  search: string
  apply: Apply
}) {
  const { t } = useTranslation()
  const cfg = snapshot.config

  const panelID = useId()
  const trigger = useRef<HTMLButtonElement>(null)
  const [paging, setPaging] = useState({ search: '', page: 1 })
  const [editing, setEditing] = useState<Target | null>(null)
  const [probeMessage, setProbeMessage] = useState('')
  const aliasTarget: Target = {
    scope: 'alias',
    line_id: lineID,
    alias: pool.alias,
  }
  const latest = useQuery({
    queryKey: ['line-manager', 'latest-probe', lineID, pool.alias],
    queryFn: () =>
      getProbeAttempts({ line_id: lineID, alias: pool.alias, page_size: 1 }),
    refetchInterval: 30000,
  })
  const probe = useMutation({
    mutationFn: (target: Target) =>
      mutateProbe('/batches', {
        request_id: uuid(),
        target: { ...target, scope: 'route_candidate' },
        mode: 'check',
        reason: 'Operator inspection',
      }),
    onSuccess: (_, target) =>
      setProbeMessage(`${target.model} · ${t('Probe queued')}`),
  })
  const rows = orderedModels(pool).map(({ channel, model }) => {
    const target: Target = {
      ...aliasTarget,
      scope: 'candidate',
      channel_id: channel.id,
      model: model.name,
    }
    const { local, block } = healthFor(states ?? [], target)
    const native = channels.find((c) => c.id === channel.id)
    const available =
      lineEnabled &&
      channel.enabled &&
      model.enabled &&
      native?.status === 1 &&
      block?.status !== 'disabled'
    const label = `${native?.name || `#${channel.id}`} / ${model.name}`
    return { channel, model, native, target, local, block, available, label }
  })
  const eligible = rows.filter((r) => r.available)
  const mixed = !!(pool.mix_groups?.length || pool.mix_singles?.length)
  const preferred = eligible.find((r) => !r.block) ?? eligible[0]
  const aggregate = useQuery({
    queryKey: [
      'line-manager',
      'operations-window',
      lineID,
      pool.alias,
      snapshot.revision,
    ],
    queryFn: () =>
      readManager<{ samples: number; failures: number }>('/operations/window', {
        line_id: lineID,
        alias: pool.alias,
      }),
    refetchInterval: 30000,
  }).data
  const last = latest.data?.items?.[0]
  if (
    onlyAnomalies &&
    states &&
    rows.length > 0 &&
    rows.every((r) => r.available && !r.block && !r.local?.failures) &&
    !aggregate?.failures &&
    last?.outcome !== 'failure'
  ) {
    return null
  }
  const poolMatches = `${lineID} ${pool.alias}`.toLowerCase().includes(search)
  const matches = rows
    .map((row, position) => ({ row, position }))
    .filter(
      ({ row }) => poolMatches || row.label.toLowerCase().includes(search)
    )
  if (!detail && !poolMatches && !matches.length) return null
  const page = Math.min(
    paging.search === search ? paging.page : 1,
    Math.max(1, Math.ceil(matches.length / candidatesPerPage))
  )

  function moveCandidate(from: number, to: number) {
    const next = structuredClone(cfg)
    const line = next.routing.lines.find((l) => l.id === lineID)
    if (!line) return
    const index = line.pools.findIndex((p) => p.alias === pool.alias)
    const order = orderedModels(pool)
    const [row] = order.splice(from, 1)
    order.splice(to, 0, row)
    line.pools[index] = withModelOrder(pool, order)
    apply(
      next,
      [
        lineID,
        pool.alias,
        row.model.name,
        t('Model call order'),
        from + 1,
        '→',
        to + 1,
      ].join(' · '),
      true
    )
  }
  function changeModel(
    channelID: number,
    name: string,
    action: 'switch' | 'switch-stop' | 'toggle'
  ) {
    const next = structuredClone(cfg)
    const line = next.routing.lines.find((l) => l.id === lineID)
    if (!line) return
    const index = line.pools.findIndex((p) => p.alias === pool.alias)
    const row = rows.find(
      (r) => r.channel.id === channelID && r.model.name === name
    )
    if (!row || index < 0) return
    if (
      action === 'toggle' &&
      row.model.enabled &&
      cfg.policies?.enabled &&
      row.channel.enabled &&
      lineEnabled &&
      row.native?.status === 1
    ) {
      const status = row.local?.status === 'disabled' ? 'available' : 'disabled'
      apply(
        cfg,
        [
          lineID,
          pool.alias,
          t(status === 'available' ? 'Enable' : 'Disable'),
          row.label,
        ].join(' · '),
        true,
        [
          {
            scope: 'route_candidate',
            line_id: lineID,
            alias: pool.alias,
            channel_id: channelID,
            model: name,
            epoch: row.local?.epoch ?? 0,
            status,
          },
        ]
      )
      return
    }
    if (action === 'toggle') {
      const model = line.pools[index].channels
        .find((c) => c.id === channelID)
        ?.models.find((m) => m.name === name)
      if (!model) return
      model.enabled = !model.enabled
    } else {
      line.pools[index] = switchCandidate(
        line.pools[index],
        channelID,
        name,
        action === 'switch-stop',
        preferred && { id: preferred.channel.id, name: preferred.model.name }
      )
    }
    let operation =
      action === 'switch' ? 'Switch preferred' : 'Switch and disable previous'
    if (action === 'toggle') {
      operation = row.model.enabled ? 'Disable' : 'Enable'
    }
    apply(next, [lineID, pool.alias, t(operation), row.label].join(' · '), true)
  }
  return (
    <article className='min-w-0 space-y-2 rounded-md border px-3 py-2'>
      {!detail && (
        <button
          type='button'
          className='block w-full min-w-0 space-y-1 text-left'
          ref={trigger}
          aria-expanded={expanded}
          aria-controls={expanded ? panelID : undefined}
          onClick={() => {
            onToggle()
            requestAnimationFrame(() =>
              trigger.current?.scrollIntoView?.({ block: 'nearest' })
            )
          }}
        >
          <span className='flex flex-wrap items-center gap-2'>
            {expanded ? (
              <ChevronDown
                aria-hidden
                className='text-muted-foreground size-4 shrink-0'
              />
            ) : (
              <ChevronRight
                aria-hidden
                className='text-muted-foreground size-4 shrink-0'
              />
            )}
            <strong className='min-w-0 flex-1 truncate' title={pool.alias}>
              {pool.alias}
            </strong>
            <Badge variant='outline' className='max-w-[30%]'>
              <span className='truncate' title={lineID}>
                {lineID}
              </span>
            </Badge>
            <Badge variant={eligible.length ? 'secondary' : 'destructive'}>
              {states ? eligible.length : '?'}/{rows.length}{' '}
              {t('Available candidates')}
            </Badge>
          </span>
          <span className='text-muted-foreground block text-sm'>
            {mixed ? (
              <span className='block'>{t('Weighted allocation')}</span>
            ) : (
              <span className='block truncate' title={preferred?.label}>
                {t('Preferred')} · {states ? (preferred?.label ?? '—') : '—'}
              </span>
            )}
            {t('Failures / samples')} ·{' '}
            {aggregate ? `${aggregate.failures}/${aggregate.samples}` : '—'}　
            {t('Last probe')} · {last ? t(last.outcome || last.status) : '—'}
          </span>
        </button>
      )}
      {expanded && (
        <div id={panelID} className='min-w-0 space-y-2 border-t pt-2'>
          {detail && (
            <h2 className='text-base font-semibold break-all'>{pool.alias}</h2>
          )}
          <p className='text-muted-foreground text-sm break-all'>
            {lineID} · {matches.length}/{rows.length} {t('Candidates')}
          </p>
          <Button
            variant='outline'
            size='sm'
            onClick={() => setEditing(aliasTarget)}
          >
            {t('Policy settings')}
          </Button>
          {!matches.length && <p>{t('No results found')}</p>}
          {editing?.scope === 'alias' && (
            <div>
              <strong className='break-all'>
                {editing.model ?? pool.alias}
              </strong>
              <OperationsPolicyForm
                key={JSON.stringify([snapshot.revision, editing])}
                config={cfg}
                target={editing}
                onApply={apply}
                disabled={false}
              />
            </div>
          )}
          {matches.length > candidatesPerPage && (
            <ManagerPagination
              page={page}
              total={matches.length}
              pageSize={candidatesPerPage}
              label='Available candidates'
              onPage={(next) => {
                setPaging({ search, page: next })
                setEditing(null)
              }}
            />
          )}
          {matches
            .slice((page - 1) * candidatesPerPage, page * candidatesPerPage)
            .map(({ row, position }) => {
              const s = row.local,
                rule = policyFor(cfg, row.target)
              let status = row.block?.status || 'available'
              if (!lineEnabled || !row.channel.enabled || !row.model.enabled) {
                status = 'Disabled in configuration'
              }
              if (row.native?.status !== 1) {
                status = 'Native channel unavailable'
              }
              let modeLabel = 'Automatic probes off'
              if (rule.recovery.enabled) {
                modeLabel =
                  rule.recovery.mode === 'inspect'
                    ? 'Probe only'
                    : 'Restore after passing probes'
              }
              let nextProbe = '—'
              if (rule.recovery.enabled && s?.next_probe && s.next_probe > 0) {
                nextProbe = formatTimestamp(s.next_probe)
              }
              if (cfg.automatic_probes_paused) {
                nextProbe = t('Automatic probes paused')
              }
              return (
                <div
                  key={JSON.stringify([row.channel.id, row.model.name])}
                  className='space-y-2 border-t py-2'
                >
                  <details className='min-w-0 text-sm'>
                    <summary
                      title={row.label}
                      className='cursor-pointer truncate font-semibold'
                    >
                      {row.label}
                    </summary>
                    <p className='pt-1 break-all select-text'>{row.label}</p>
                  </details>
                  <p className='text-muted-foreground text-sm break-words'>
                    {t(status)}{' '}
                    {row.block?.reason && diagnosticLabel(t, row.block.reason)}
                    　{t('Failures / samples')} ·{' '}
                    {s ? `${s.failures}/${s.samples}` : '—'}　
                    {t('Minimum samples')} · {rule.health.min_samples}　
                    {s &&
                      s.samples < rule.health.min_samples &&
                      !rule.health.instant_failure && (
                        <span>
                          {t('Waiting for more samples')} ·{' '}
                          {rule.health.min_samples - s.samples}　
                        </span>
                      )}
                    {t('Sample window (seconds)')} ·{' '}
                    {rule.health.window_seconds}　{t(rule.health.comparison)} ·{' '}
                    {Math.round(
                      100 *
                        (rule.health.comparison === 'failure_at_least'
                          ? rule.health.failure_threshold
                          : rule.health.success_threshold)
                    )}
                    %　{t(rule.health.action)}　{t(modeLabel)}　{' '}
                    {t('Next probe')} · {nextProbe}
                  </p>
                  <CandidateProbeDetails
                    lineID={lineID}
                    alias={pool.alias}
                    channelID={row.channel.id}
                    model={row.model.name}
                    rule={rule.recovery}
                    maintenance={!!cfg.maintenance}
                    revision={snapshot.revision}
                    epoch={s?.epoch}
                  />
                  <div className='flex flex-wrap gap-2'>
                    {!mixed && (
                      <>
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={position === 0}
                          onClick={() => moveCandidate(position, position - 1)}
                        >
                          {t('Move model up')}
                        </Button>
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={position + 1 === rows.length}
                          onClick={() => moveCandidate(position, position + 1)}
                        >
                          {t('Move model down')}
                        </Button>
                      </>
                    )}
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        changeModel(row.channel.id, row.model.name, 'toggle')
                      }
                    >
                      {t(
                        row.model.enabled && row.local?.status !== 'disabled'
                          ? 'Disable'
                          : 'Enable'
                      )}
                    </Button>
                    {s?.status === 'deprioritized' && row.block === s && (
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() =>
                          apply(cfg, `${row.label} · ${t('Restore')}`, true, [
                            {
                              scope: 'route_candidate',
                              line_id: lineID,
                              alias: pool.alias,
                              channel_id: row.channel.id,
                              model: row.model.name,
                              epoch: s.epoch,
                              status: 'available',
                            },
                          ])
                        }
                      >
                        {t('Restore')}
                      </Button>
                    )}
                    {!mixed && row !== preferred && row.model.enabled && (
                      <>
                        <Button
                          size='sm'
                          variant='outline'
                          onClick={() =>
                            changeModel(
                              row.channel.id,
                              row.model.name,
                              'switch'
                            )
                          }
                        >
                          {t('Switch preferred')}
                        </Button>
                        {preferred && (
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() =>
                              changeModel(
                                row.channel.id,
                                row.model.name,
                                'switch-stop'
                              )
                            }
                          >
                            {t('Switch and disable previous')}
                          </Button>
                        )}
                      </>
                    )}
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={
                        probe.isPending ||
                        !lineEnabled ||
                        !row.channel.enabled ||
                        row.native?.status !== 1
                      }
                      onClick={() => {
                        setProbeMessage('')
                        probe.mutate(row.target)
                      }}
                    >
                      {t('Probe now')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setEditing(row.target)}
                    >
                      {t('Policy settings')}
                    </Button>
                  </div>
                  {editing?.scope === 'candidate' &&
                    editing.channel_id === row.channel.id &&
                    editing.model === row.model.name && (
                      <div>
                        <strong className='break-all'>
                          {editing.model ?? pool.alias}
                        </strong>
                        <OperationsPolicyForm
                          key={JSON.stringify([snapshot.revision, editing])}
                          config={cfg}
                          target={editing}
                          onApply={apply}
                          disabled={false}
                        />
                      </div>
                    )}
                </div>
              )
            })}
          {probeMessage && <p role='status'>{probeMessage}</p>}
          {probe.isError && (
            <p role='alert'>
              {diagnosticLabel(t, getServerErrorMessage(probe.error))}
            </p>
          )}
          {!detail && (
            <Button
              size='sm'
              variant='ghost'
              onClick={() => {
                onToggle()
                trigger.current?.focus({ preventScroll: true })
                trigger.current?.scrollIntoView({ block: 'nearest' })
              }}
            >
              <ChevronDown aria-hidden className='rotate-180' />
              {t('Collapse')}
            </Button>
          )}
        </div>
      )}
    </article>
  )
}

function CandidateProbeDetails({
  lineID,
  alias,
  channelID,
  model,
  rule,
  maintenance,
  revision,
  epoch,
}: {
  lineID: string
  alias: string
  channelID: number
  model: string
  rule: Config['recovery']
  maintenance: boolean
  revision: number
  epoch?: number
}) {
  const { t } = useTranslation()
  const history = useQuery({
    queryKey: [
      'line-manager',
      'candidate-probes',
      lineID,
      alias,
      channelID,
      model,
      revision,
      epoch,
    ],
    queryFn: () =>
      getProbeAttempts({
        line_id: lineID,
        alias,
        channel_id: channelID,
        model,
        page_size: 100,
        revision,
        epoch,
      }),
    refetchInterval: 10000,
  })
  const attempts = history.data?.items ?? []
  const latest = attempts[0]
  const round = attempts.filter(
    (a) => a.task_id === latest?.task_id && a.outcome
  )
  let passed = 0
  for (const a of round) {
    if (a.outcome === 'success') passed++
    else if (rule.consecutive) break
  }
  const needed = rule.mode ? rule.successes : 1
  let progress = `${t('Successful probes remaining')} ${needed - passed}`
  if (passed >= needed) {
    progress = t(
      maintenance ? 'Ready after maintenance' : 'Probe threshold reached'
    )
  }
  return (
    <p className='text-muted-foreground text-sm break-words'>
      {t('Last probe')} · {latest ? t(latest.outcome || latest.status) : '—'}　
      {latest && progress}
    </p>
  )
}
