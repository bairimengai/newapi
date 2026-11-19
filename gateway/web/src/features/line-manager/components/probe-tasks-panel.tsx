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
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { diagnosticLabel } from '../diagnostic-label'
import { getProbeTasks, getProbeTask, getProbeAttempts } from '../probes-api'
import { ManagerPagination } from './manager-pagination'

export function ProbeTasksPanel() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [batchID, setBatchID] = useState('')
  const [key, setKey] = useState('')
  const [selected, setSelected] = useState('')
  const [attemptPage, setAttemptPage] = useState(1)
  const attempts = useQuery({
    queryKey: ['line-manager', 'probe-attempts', selected, attemptPage],
    queryFn: () =>
      getProbeAttempts({ task_id: selected, page: attemptPage, page_size: 20 }),
    enabled: !!selected,
    refetchInterval: 15000,
  })
  const query = useQuery({
    queryKey: ['line-manager', 'probes', page, status, batchID, key],
    queryFn: () =>
      getProbeTasks({
        page,
        page_size: 20,
        status: status || undefined,
        batch_id: batchID || undefined,
        key: key || undefined,
      }),
    refetchInterval: 15000,
  })
  const detail = useQuery({
    queryKey: ['line-manager', 'probe', selected],
    queryFn: () => getProbeTask(selected),
    enabled: !!selected,
    refetchInterval: 15000,
  })
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <h3 className='font-medium'>{t('Recovery probe history')}</h3>
      <div className='grid gap-3 sm:grid-cols-3'>
        <Field>
          <FieldLabel htmlFor='task-status'>
            {t('Task status filter')}
          </FieldLabel>
          <Input
            id='task-status'
            value={status}
            onChange={(event) => {
              setStatus(event.target.value)
              setPage(1)
            }}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor='task-batch'>{t('Batch ID filter')}</FieldLabel>
          <Input
            id='task-batch'
            value={batchID}
            onChange={(event) => {
              setBatchID(event.target.value)
              setPage(1)
            }}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor='task-key'>
            {t('Health entity filter')}
          </FieldLabel>
          <Input
            id='task-key'
            value={key}
            onChange={(event) => {
              setKey(event.target.value)
              setPage(1)
            }}
          />
        </Field>
      </div>
      {query.isError && (
        <ErrorState
          onRetry={() => {
            void query.refetch()
          }}
        />
      )}
      <StaticDataTable
        data={query.data?.items ?? []}
        getRowKey={(row) => row.id}
        emptyContent={query.isPending ? t('Loading...') : t('No probe tasks')}
        columns={[
          {
            id: 'id',
            header: t('Task'),
            cell: (row) => (
              <Button
                variant='link'
                onClick={() => {
                  setSelected(row.id)
                  setAttemptPage(1)
                }}
              >
                {row.id}
              </Button>
            ),
          },
          {
            id: 'time',
            header: t('Time'),
            cell: (row) => formatTimestamp(row.created_at),
          },
          { id: 'status', header: t('Status'), cell: (row) => t(row.status) },
          {
            id: 'mode',
            header: t('Mode'),
            cell: (row) => t(row.mode || 'recovery'),
          },
          {
            id: 'counts',
            header: t('Planned / actual / successful'),
            cell: (row) =>
              `${formatNumber(row.planned)} / ${formatNumber(row.actual)} / ${formatNumber(row.successes)}`,
          },
          {
            id: 'reason',
            header: t('Reason'),
            cell: (row) => diagnosticLabel(t, row.reason),
          },
        ]}
      />
      <ManagerPagination
        label='Probe task pagination'
        page={page}
        total={query.data?.total ?? 0}
        onPage={setPage}
        pending={query.isFetching}
      />
      {detail.isError && (
        <ErrorState
          onRetry={() => {
            void detail.refetch()
          }}
        />
      )}
      {detail.data?.task.details_expired && (
        <p role='status'>
          {t(
            'Probe attempt details expired under the configured retention policy.'
          )}
        </p>
      )}
      {attempts.isError && (
        <ErrorState
          onRetry={() => {
            void attempts.refetch()
          }}
        />
      )}
      {attempts.data && (
        <StaticDataTable
          data={attempts.data.items ?? []}
          getRowKey={(row) => row.id}
          columns={[
            {
              id: 'target',
              header: t('Configured target'),
              cell: (row) =>
                `${row.line_id || ''} / ${row.alias || ''} / #${row.channel_id} / ${row.model}`,
            },
            {
              id: 'result',
              header: t('Result'),
              cell: (row) => `${t(row.status)} / ${t(row.outcome)}`,
            },
            {
              id: 'source',
              header: t('Usage source'),
              cell: (row) => t(row.usage_source || 'unknown'),
            },
            {
              id: 'usage',
              header: t('Input / output tokens'),
              cell: (row) =>
                row.input_tokens == null || row.output_tokens == null
                  ? t('Unknown')
                  : `${formatNumber(row.input_tokens)} / ${formatNumber(row.output_tokens)}`,
            },
            {
              id: 'budget',
              header: t('Reserved / accounted tokens'),
              cell: (row) =>
                `${formatNumber(row.reserved_tokens)} / ${formatNumber(row.accounted_tokens)}`,
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => diagnosticLabel(t, row.reason),
            },
          ]}
        />
      )}
      {selected && (
        <ManagerPagination
          label='Probe attempt pagination'
          page={attemptPage}
          total={attempts.data?.total ?? 0}
          onPage={setAttemptPage}
          pending={attempts.isFetching}
        />
      )}
    </section>
  )
}
