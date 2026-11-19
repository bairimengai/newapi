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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getStates } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import {
  getProbeBatches,
  getProbeBatch,
  mutateProbe,
  type ProbeBatch,
} from '../probes-api'
import { ManagerPagination } from './manager-pagination'

export function ProbeBatchesPanel() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [page, setPage] = useState(1)
  const [open, setOpen] = useState(false)
  const [keys, setKeys] = useState<string[]>([])
  const [mode, setMode] = useState('inspection')
  const [reason, setReason] = useState('')
  const [requestID, setRequestID] = useState(() => crypto.randomUUID())
  const [selected, setSelected] = useState('')
  const [action, setAction] = useState<{ id: string; action: string } | null>(
    null
  )
  const [actionReason, setActionReason] = useState('')
  const query = useQuery({
    queryKey: ['line-manager', 'probe-batches', page],
    queryFn: () => getProbeBatches({ page, page_size: 20 }),
    refetchInterval: 15000,
  })
  const states = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    enabled: open,
  })
  const detail = useQuery({
    queryKey: ['line-manager', 'probe-batch', selected],
    queryFn: () => getProbeBatch(selected),
    enabled: !!selected,
    refetchInterval: 15000,
  })
  const invalidate = () => {
    void client.invalidateQueries({
      queryKey: ['line-manager', 'probe-batches'],
    })
    void client.invalidateQueries({ queryKey: ['line-manager', 'probe-batch'] })
    void client.invalidateQueries({ queryKey: ['line-manager', 'probes'] })
  }
  const create = useMutation({
    mutationFn: () =>
      mutateProbe<{ batch: ProbeBatch }>('/batches', {
        request_id: requestID,
        keys,
        mode,
        reason: reason.trim(),
      }),
    onSuccess: (value) => {
      setOpen(false)
      setSelected(value.batch.id)
      invalidate()
    },
  })
  const change = useMutation({
    mutationFn: () =>
      mutateProbe(`/batches/${encodeURIComponent(action?.id ?? '')}/actions`, {
        action: action?.action,
        reason: actionReason.trim(),
      }),
    onSuccess: () => {
      setAction(null)
      invalidate()
    },
  })
  const edit = () => {
    setRequestID(crypto.randomUUID())
    create.reset()
  }
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 className='font-medium'>{t('Probe batches')}</h3>
        <Button
          onClick={() => {
            setOpen(true)
            setKeys([])
            setReason('')
            edit()
          }}
        >
          {t('Create probe batch')}
        </Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Inspection records evidence without changing health. Recovery applies only to automatic penalties. Manual disables and native restrictions remain in force. Probes may consume supplier tokens.'
        )}
      </p>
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
        emptyContent={query.isPending ? t('Loading...') : t('No probe batches')}
        columns={[
          {
            id: 'id',
            header: t('Batch'),
            cell: (row) => (
              <Button variant='link' onClick={() => setSelected(row.id)}>
                {row.id}
              </Button>
            ),
          },
          { id: 'mode', header: t('Mode'), cell: (row) => t(row.mode) },
          { id: 'status', header: t('Status'), cell: (row) => t(row.status) },
          {
            id: 'time',
            header: t('Time'),
            cell: (row) => formatTimestamp(row.created_at),
          },
          {
            id: 'actions',
            header: t('Actions'),
            cell: (row) => (
              <div className='flex flex-wrap gap-2'>
                {[
                  ...(row.status === 'active' ? ['pause', 'cancel'] : []),
                  ...(row.status === 'paused' ? ['resume', 'cancel'] : []),
                ].map((value) => (
                  <Button
                    key={value}
                    variant='outline'
                    onClick={() => {
                      setAction({ id: row.id, action: value })
                      setActionReason('')
                      change.reset()
                    }}
                  >
                    {t(value)}
                  </Button>
                ))}
              </div>
            ),
          },
        ]}
      />
      <ManagerPagination
        label='Probe batch pagination'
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
      {detail.data && (
        <StaticDataTable
          data={detail.data.tasks ?? []}
          getRowKey={(row) => row.id}
          columns={[
            { id: 'id', header: t('Task'), cell: (row) => row.id },
            { id: 'target', header: t('Scope'), cell: (row) => row.key },
            { id: 'status', header: t('Status'), cell: (row) => t(row.status) },
            {
              id: 'counts',
              header: t('Planned / actual / successful'),
              cell: (row) =>
                `${row.planned} / ${row.actual} / ${row.successes}`,
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => diagnosticLabel(t, row.reason),
            },
          ]}
        />
      )}
      {detail.data?.actions && (
        <>
          <h4 className='font-medium'>
            {t('Recent batch audit actions (up to 200)')}
          </h4>
          <StaticDataTable
            data={detail.data.actions}
            getRowKey={(row) => String(row.id)}
            columns={[
              { id: 'actor', header: t('Actor'), cell: (row) => row.actor },
              {
                id: 'action',
                header: t('Action'),
                cell: (row) => t(row.action),
              },
              {
                id: 'reason',
                header: t('Reason'),
                cell: (row) => diagnosticLabel(t, row.reason),
              },
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => formatTimestamp(row.created_at),
              },
            ]}
          />
        </>
      )}
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!create.isPending) setOpen(value)
        }}
        title={t('Create probe batch')}
        description={t(
          'Choose at most 100 existing health entities. This action schedules real upstream calls, subject to budgets and native restrictions.'
        )}
        footer={
          <Button
            disabled={
              create.isPending ||
              keys.length === 0 ||
              keys.length > 100 ||
              !reason.trim() ||
              states.isError
            }
            onClick={() => create.mutate()}
          >
            {t('Schedule probe batch')}
          </Button>
        }
      >
        <div className='space-y-3'>
          {states.isError && (
            <ErrorState
              onRetry={() => {
                void states.refetch()
              }}
            />
          )}
          <Field>
            <FieldLabel htmlFor='probe-batch-targets'>
              {t('Probe targets')}
            </FieldLabel>
            <MultiSelect
              id='probe-batch-targets'
              placeholder={t('Probe targets')}
              options={(Array.isArray(states.data) ? states.data : []).map(
                (state) => ({
                  value: state.key,
                  label: `${state.key} · ${t(state.status)}`,
                })
              )}
              selected={keys}
              onChange={(value) => {
                setKeys(value)
                edit()
              }}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='probe-batch-mode'>
              {t('Probe mode')}
            </FieldLabel>
            <NativeSelect
              id='probe-batch-mode'
              value={mode}
              onChange={(event) => {
                setMode(event.target.value)
                edit()
              }}
            >
              <NativeSelectOption value='inspection'>
                {t('Inspection only')}
              </NativeSelectOption>
              <NativeSelectOption value='recovery'>
                {t('Recovery')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
          <Field>
            <FieldLabel htmlFor='probe-batch-reason'>
              {t('Batch reason')}
            </FieldLabel>
            <Input
              id='probe-batch-reason'
              value={reason}
              onChange={(event) => {
                setReason(event.target.value)
                edit()
              }}
            />
          </Field>
          {create.isError && (
            <p role='alert'>
              {getServerErrorMessage(
                create.error,
                t('Unable to create probe batch')
              )}
            </p>
          )}
        </div>
      </Dialog>
      <ConfirmDialog
        open={action !== null}
        onOpenChange={(value) => {
          if (!value && !change.isPending) setAction(null)
        }}
        title={t('Change probe batch state')}
        desc={t(
          'Pausing or cancelling blocks later calls. In-flight calls still finish and their usage remains accounted.'
        )}
        disabled={!actionReason.trim()}
        isLoading={change.isPending}
        handleConfirm={() => change.mutate()}
      >
        <p>
          {t(action?.action ?? '')} · {action?.id}
        </p>
        <Field>
          <FieldLabel htmlFor='probe-action-reason'>
            {t('Reason for batch change')}
          </FieldLabel>
          <Input
            id='probe-action-reason'
            value={actionReason}
            onChange={(event) => setActionReason(event.target.value)}
          />
        </Field>
        {change.isError && (
          <p role='alert'>
            {getServerErrorMessage(
              change.error,
              t('Unable to change probe batch')
            )}
          </p>
        )}
      </ConfirmDialog>
    </section>
  )
}
