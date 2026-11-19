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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { readManager } from '../api'
import type { Config } from '../types'
import { ClusterProtocolPanel } from './cluster-protocol-panel'
import { PolicyWindowsPanel } from './policy-windows-panel'
import { ProbeBatchesPanel } from './probe-batches-panel'
import { ProbeBudgetsPanel } from './probe-budgets-panel'
import { ProbeCostPanel } from './probe-cost-panel'
import { ProbeTasksPanel } from './probe-tasks-panel'
import {
  ExecutionStatusPanel,
  SpoolScopeNote,
  type ExecutionStatus,
} from './runtime-scopes'
import { SpoolQuarantinePanel } from './spool-quarantine-panel'
import { StorageCapacityPanel } from './storage-capacity-panel'

type Operations = {
  execution?: ExecutionStatus
  database_available?: boolean
  pending_backfill: number | null
  spool: {
    node?: string
    enabled: boolean
    ready: boolean
    pending: number
    bytes: number
    reserved: number
    lost: number
    write_failures: number
    replayed: number
    last_error: string
    counter_persistence_error?: string
  }
  runs: {
    id: number
    kind: string
    created_at: number
    processed: number
    error: string
  }[]
}
export function OperationsPanel({ config }: { config: Config }) {
  const { t } = useTranslation()
  const [target, setTarget] = useState('0')
  const targets = config.routing.lines.flatMap((line) =>
    line.pools.flatMap((pool) =>
      pool.channels.flatMap((ch) =>
        ch.models.map((model) => ({
          line_id: line.id,
          alias: pool.alias,
          channel_id: ch.id,
          model: model.name,
        }))
      )
    )
  )
  const chosen = targets[Number(target)]
  const diagnostic = useQuery({
    queryKey: ['line-manager', 'diagnostics'],
    queryFn: () => readManager<Operations>('/diagnostics'),
  })
  const policy = useQuery({
    queryKey: ['line-manager', 'effective', chosen],
    queryFn: () =>
      readManager<{
        policy: {
          sources: Record<string, string>
          health: { min_samples: number; success_threshold: number }
          quality: { min_output_tokens: number }
          recovery: { attempts: number; successes: number }
        }
      }>('/policies/effective', chosen),
    enabled: !!chosen,
  })
  const refresh = () => {
    void diagnostic.refetch()
    if (chosen) void policy.refetch()
  }
  return (
    <div className='space-y-5'>
      <ClusterProtocolPanel />
      <StorageCapacityPanel />
      {diagnostic.data?.execution && (
        <ExecutionStatusPanel data={diagnostic.data.execution} />
      )}
      <Button variant='outline' onClick={refresh}>
        {t('Refresh operations')}
      </Button>
      {diagnostic.isPending && <LoadingState />}
      {diagnostic.isError && <ErrorState onRetry={refresh} />}
      {diagnostic.data && (
        <section className='space-y-3 rounded-lg border p-4'>
          <h3 className='font-medium'>{t('Diagnostic durability')}</h3>
          {diagnostic.data.database_available === false && (
            <p role='alert'>
              {t(
                'Database unavailable. Durable spool status remains available; database-backed diagnostics and management may be temporarily unavailable.'
              )}
            </p>
          )}
          <p>
            {t('Pending historical indexing')}:{' '}
            {diagnostic.data.pending_backfill === null
              ? t('Unknown')
              : formatNumber(diagnostic.data.pending_backfill)}
          </p>
          <div className='grid gap-3 text-sm sm:grid-cols-3'>
            {Object.entries(diagnostic.data.spool)
              .filter(
                ([key, v]) =>
                  key !== 'single_instance' &&
                  (typeof v === 'number' || typeof v === 'boolean')
              )
              .map(([key, value]) => (
                <p key={key}>
                  {t(key)}:{' '}
                  {typeof value === 'boolean'
                    ? t(value ? 'Yes' : 'No')
                    : formatNumber(Number(value))}
                </p>
              ))}
          </div>
          <SpoolScopeNote
            enabled={diagnostic.data.spool.enabled}
            node={diagnostic.data.spool.node}
          />
          {diagnostic.data.spool.counter_persistence_error && (
            <p role='alert'>
              {t('Counter persistence error')}:{' '}
              {diagnostic.data.spool.counter_persistence_error}
            </p>
          )}
          {diagnostic.data.spool.last_error && (
            <p role='alert'>{diagnostic.data.spool.last_error}</p>
          )}
        </section>
      )}
      <section className='space-y-3 rounded-lg border p-4'>
        <h3 className='font-medium'>{t('Effective published policy')}</h3>
        <Field>
          <FieldLabel htmlFor='effective-target'>
            {t('Configured target')}
          </FieldLabel>
          <NativeSelect
            id='effective-target'
            value={target}
            onChange={(e) => setTarget(e.target.value)}
          >
            {targets.map((v, i) => (
              <NativeSelectOption key={JSON.stringify(v)} value={String(i)}>
                {v.line_id} / {v.alias} / #{v.channel_id} / {v.model}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        {chosen && policy.isPending && <LoadingState />}
        {policy.isError && (
          <ErrorState
            onRetry={() => {
              void policy.refetch()
            }}
          />
        )}
        {policy.data && (
          <dl className='grid gap-3 text-sm sm:grid-cols-3'>
            {Object.entries(policy.data.policy.sources ?? {}).map(
              ([key, value]) => (
                <div key={key}>
                  <dt>{t(key)}</dt>
                  <dd>{t(value)}</dd>
                </div>
              )
            )}
            <div>
              <dt>{t('Minimum samples')}</dt>
              <dd>{formatNumber(policy.data.policy.health.min_samples)}</dd>
            </div>
            <div>
              <dt>{t('Minimum output tokens')}</dt>
              <dd>
                {formatNumber(policy.data.policy.quality.min_output_tokens)}
              </dd>
            </div>
            <div>
              <dt>{t('Successes required to recover')}</dt>
              <dd>
                {formatNumber(policy.data.policy.recovery.successes)} /{' '}
                {formatNumber(policy.data.policy.recovery.attempts)}
              </dd>
            </div>
          </dl>
        )}
      </section>
      <PolicyWindowsPanel />
      <ProbeBatchesPanel />
      <SpoolQuarantinePanel />
      <ProbeBudgetsPanel />
      <ProbeCostPanel />
      <ProbeTasksPanel />
      {diagnostic.data && (
        <StaticDataTable
          data={diagnostic.data.runs ?? []}
          getRowKey={(row) => String(row.id)}
          emptyContent={t('No maintenance runs')}
          columns={[
            {
              id: 'kind',
              header: t('Maintenance'),
              cell: (row) => t(row.kind),
            },
            {
              id: 'time',
              header: t('Time'),
              cell: (row) => formatTimestamp(row.created_at),
            },
            {
              id: 'processed',
              header: t('Processed records'),
              cell: (row) => formatNumber(row.processed),
            },
            {
              id: 'error',
              header: t('Error'),
              cell: (row) => row.error || '—',
            },
          ]}
        />
      )}
    </div>
  )
}
