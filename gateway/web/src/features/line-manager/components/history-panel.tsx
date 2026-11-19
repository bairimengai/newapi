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
import { toast } from 'sonner'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { formatTimestamp } from '@/lib/format'

import { getVersions, readManager, rollbackConfig } from '../api'
import type { ConfigRevision, Incident, Page, Version } from '../types'
import { EventEvidence } from './event-evidence'

export function HistoryPanel(props: {
  snapshot: ConfigRevision
  onSaved: (value: ConfigRevision) => void
}) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<Version | null>(null)
  const [note, setNote] = useState('')
  const queryClient = useQueryClient()
  const query = useQuery({
    queryKey: ['line-manager', 'versions'],
    queryFn: getVersions,
  })
  const mutation = useMutation({
    mutationFn: rollbackConfig,
    onSuccess: (value) => {
      props.onSaved(value)
      setSelected(null)
      void queryClient.invalidateQueries({
        queryKey: ['line-manager', 'versions'],
      })
      toast.success(t('Configuration restored as a new revision'))
    },
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        onRetry={() => {
          void query.refetch()
        }}
      />
    )
  }
  return (
    <div className='space-y-4'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Rollback creates a new revision from a historical configuration. It does not erase history or change requests already in progress.'
        )}
      </p>
      <StaticDataTable<Version>
        data={query.data ?? []}
        getRowKey={(row) => row.id}
        emptyContent={t('No published revisions yet')}
        columns={[
          { id: 'id', header: t('Revision'), cell: (row) => row.id },
          {
            id: 'time',
            header: t('Published at'),
            cell: (row) => formatTimestamp(row.created_at),
          },
          {
            id: 'actor',
            header: t('Administrator ID'),
            cell: (row) => row.actor_id,
          },
          {
            id: 'note',
            header: t('Change reason'),
            cell: (row) => (
              <p className='max-w-lg break-words whitespace-pre-wrap'>
                {row.note}
              </p>
            ),
          },
          {
            id: 'action',
            header: t('Actions'),
            cell: (row) => (
              <Button
                variant='outline'
                disabled={row.id === props.snapshot.revision}
                onClick={() => {
                  setSelected(row)
                  setNote('')
                }}
              >
                {row.id === props.snapshot.revision
                  ? t('Current revision')
                  : t('Roll back')}
              </Button>
            ),
          },
        ]}
      />
      <Dialog
        open={!!selected}
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) setSelected(null)
        }}
        title={t('Confirm configuration rollback')}
        description={t(
          'All routing, binding, quality, health, recovery and alert settings will be restored to the selected revision for new requests. Runtime health history remains.'
        )}
        footer={
          <>
            <Button
              variant='outline'
              disabled={mutation.isPending}
              onClick={() => setSelected(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={!note.trim() || mutation.isPending}
              onClick={() => {
                if (selected) {
                  mutation.mutate({
                    revision: selected.id,
                    expected_revision: props.snapshot.revision,
                    note,
                  })
                }
              }}
            >
              {t('Restore revision')}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <p>
            {t('Target revision')}: {selected?.id}
          </p>
          <p className='text-muted-foreground whitespace-pre-wrap'>
            {selected?.note}
          </p>
          <Field>
            <FieldLabel htmlFor='rollback-reason'>
              {t('Rollback reason')}
            </FieldLabel>
            <Input
              id='rollback-reason'
              value={note}
              onChange={(event) => setNote(event.target.value)}
            />
          </Field>
        </div>
      </Dialog>
    </div>
  )
}

export function IncidentPanel() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['line-manager', 'incidents', page],
    queryFn: () =>
      readManager<Page<Incident>>('/incidents', { page, page_size: 20 }),
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        onRetry={() => {
          void query.refetch()
        }}
      />
    )
  }
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Channel transitions and email delivery history. Delivery failures remain visible for investigation.'
          )}
        </p>
        <Button
          variant='outline'
          disabled={query.isFetching}
          onClick={() => {
            void query.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      <StaticDataTable<Incident>
        data={query.data.items ?? []}
        getRowKey={(row) => row.id}
        tableClassName='min-w-[820px]'
        emptyContent={t('No events recorded')}
        columns={[
          {
            id: 'time',
            header: t('Time'),
            cell: (row) => formatTimestamp(row.created_at),
          },
          {
            id: 'kind',
            header: t('Event / target'),
            cell: (row) => (
              <div>
                <p>{t(row.kind)}</p>
                <p className='text-muted-foreground max-w-48 text-xs break-all'>
                  {row.key}
                </p>
              </div>
            ),
          },
          {
            id: 'detail',
            header: t('Details'),
            cell: (row) => (
              <div className='max-w-xl text-sm break-words whitespace-pre-wrap'>
                <EventEvidence detail={row.detail} />
                {row.request_id && (
                  <p className='mt-2 font-mono text-xs'>{row.request_id}</p>
                )}
              </div>
            ),
          },
          {
            id: 'delivery',
            header: t('Email delivery'),
            cell: (row) => (
              <div className='max-w-xs space-y-1 text-xs break-words whitespace-pre-wrap'>
                <p>
                  {row.delivery === 'queued'
                    ? t('Notifications created')
                    : t(row.delivery)}{' '}
                  · {t('Attempts')}: {row.tries}
                </p>
                {row.next_attempt > 0 && (
                  <p>
                    {t('Next attempt')}: {formatTimestamp(row.next_attempt)}
                  </p>
                )}
                {row.last_error && (
                  <p className='text-destructive'>{row.last_error}</p>
                )}
              </div>
            ),
          },
        ]}
      />
      <div className='flex items-center justify-end gap-3'>
        <Button
          variant='outline'
          disabled={page <= 1}
          onClick={() => setPage(page - 1)}
        >
          {t('Previous')}
        </Button>
        <span className='text-sm'>{page}</span>
        <Button
          variant='outline'
          disabled={page * 20 >= query.data.total}
          onClick={() => setPage(page + 1)}
        >
          {t('Next')}
        </Button>
      </div>
    </div>
  )
}
