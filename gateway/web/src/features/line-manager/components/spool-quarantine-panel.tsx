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
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { api } from '@/lib/api'
import { formatNumber, formatTimestamp } from '@/lib/format'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { readManager } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import { ManagerPagination } from './manager-pagination'

type QuarantineItem = {
  id: string
  kind: string
  created_at: number
  size: number
  reason: string
  retries: number
  last_actor_id?: number
  last_note?: string
}
export function SpoolQuarantinePanel() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [selected, setSelected] = useState<QuarantineItem | null>(null)
  const [note, setNote] = useState('')
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['line-manager', 'quarantine', page],
    queryFn: () =>
      readManager<{ items: QuarantineItem[]; total: number }>(
        '/diagnostics/spool/quarantine',
        { page, page_size: 20 }
      ),
  })
  const retry = useMutation({
    mutationFn: async () =>
      requireServerSuccess(
        (
          await api.post(
            `/api/line-manager/diagnostics/spool/quarantine/${encodeURIComponent(selected?.id ?? '')}/retry`,
            { note: note.trim() }
          )
        ).data
      ),
    onSuccess: () => {
      setSelected(null)
      void query.refetch()
      void client.invalidateQueries({
        queryKey: ['line-manager', 'diagnostics'],
      })
    },
  })
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <div className='flex flex-wrap justify-between gap-3'>
        <h3 className='font-medium'>{t('Quarantined diagnostics')}</h3>
        <Button
          variant='outline'
          onClick={() => {
            void query.refetch()
          }}
        >
          {t('Refresh quarantine')}
        </Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Quarantine preserves records that could not be safely replayed. Retrying validates the original record; it does not edit evidence, repeat a model request, or send a test email.'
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
        emptyContent={
          query.isPending ? t('Loading...') : t('No quarantined records')
        }
        columns={[
          {
            id: 'id',
            header: t('Record'),
            cell: (row) => <span className='break-all'>{row.id}</span>,
          },
          { id: 'kind', header: t('Type'), cell: (row) => t(row.kind) },
          {
            id: 'time',
            header: t('Time'),
            cell: (row) => formatTimestamp(row.created_at),
          },
          {
            id: 'size',
            header: t('Bytes'),
            cell: (row) => formatNumber(row.size),
          },
          {
            id: 'reason',
            header: t('Reason'),
            cell: (row) => diagnosticLabel(t, row.reason),
          },
          {
            id: 'retry',
            header: t('Retries'),
            cell: (row) => formatNumber(row.retries),
          },
          {
            id: 'action',
            header: t('Actions'),
            cell: (row) => (
              <Button
                variant='outline'
                onClick={() => {
                  setSelected(row)
                  setNote('')
                  retry.reset()
                }}
              >
                {t('Retry original record')}
              </Button>
            ),
          },
        ]}
      />
      <ManagerPagination
        label='Quarantine pagination'
        page={page}
        total={query.data?.total ?? 0}
        onPage={setPage}
        pending={query.isFetching}
      />
      <ConfirmDialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open && !retry.isPending) setSelected(null)
        }}
        title={t('Retry original record')}
        desc={t(
          'Malformed records and identity conflicts remain quarantined. Record why the original evidence should be retried.'
        )}
        disabled={!note.trim()}
        isLoading={retry.isPending}
        handleConfirm={() => retry.mutate()}
      >
        <p className='break-all'>{selected?.id}</p>
        <Field>
          <FieldLabel htmlFor='quarantine-retry-note'>
            {t('Retry reason')}
          </FieldLabel>
          <Input
            id='quarantine-retry-note'
            value={note}
            onChange={(event) => setNote(event.target.value)}
          />
        </Field>
        {retry.isError && (
          <p role='alert'>
            {getServerErrorMessage(retry.error, t('Record retry failed'))}
          </p>
        )}
      </ConfirmDialog>
    </section>
  )
}
