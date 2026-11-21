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
import { v4 as uuidv4 } from 'uuid'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { downloadCsv } from '@/features/usage-logs/lib/export'
import { api } from '@/lib/api'
import { formatNumber, formatTimestamp } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { readManager, type TraceQuery } from '../api'
import type { Page } from '../types'

type ExportJob = {
  lease_until?: number
  run_attempts?: number
  id: string
  created_at: number
  cutoff_at: number
  snapshot_at: number
  expires_at: number
  completed_at: number
  status: string
  max_rows: number
  total_rows: number
  exported_rows: number
  bytes: number
  error: string
}
type CreateExport = {
  request_id: string
  filters: Record<string, string>
  max_rows: number
}

export function ExportJobsPanel(props: { filters: TraceQuery }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const [maxRows, setMaxRows] = useState(100000)
  const [requestID, setRequestID] = useState('')
  const [filters, setFilters] = useState<Record<string, string>>({})
  const query = useQuery({
    queryKey: ['line-manager', 'exports', page],
    queryFn: () =>
      readManager<Page<ExportJob>>('/exports', { page, page_size: 20 }),
    enabled: open,
    refetchInterval: (state) =>
      open &&
      state.state.data?.items?.some(
        (item) => item.status === 'queued' || item.status === 'running'
      )
        ? 5000
        : false,
  })
  const create = useMutation({
    mutationFn: async (body: CreateExport) =>
      requireServerSuccess(
        (
          await api.post<{
            success: boolean
            message?: string
            data: ExportJob
          }>('/api/line-manager/exports', body)
        ).data
      ).data,
    onSuccess: () => {
      setRequestID(uuidv4())
      void client.invalidateQueries({ queryKey: ['line-manager', 'exports'] })
    },
  })
  const download = useMutation({
    mutationFn: async (job: ExportJob) => {
      const response = await api.get<string>(
        `/api/line-manager/exports/${job.id}/download`,
        { responseType: 'text', disableDuplicate: true }
      )
      if (!String(response.headers['content-type']).includes('text/csv')) {
        throw new Error('The server did not return a CSV export')
      }
      downloadCsv(`line-manager-export-${job.id}.csv`, [
        response.data.replace(/^\uFEFF/, ''),
      ])
    },
  })
  return (
    <>
      <Button
        type='button'
        variant='outline'
        onClick={() => {
          setFilters(
            Object.fromEntries(
              Object.entries(props.filters)
                .filter(([, value]) => value !== undefined && value !== '')
                .map(([key, value]) => [key, String(value)])
            )
          )
          setRequestID(uuidv4())
          create.reset()
          setOpen(true)
        }}
      >
        {t('Background export jobs')}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t('Background export jobs')}
        description={t(
          'Create an authenticated export from the applied search filters. Jobs and downloads belong to the creating administrator and expire after 24 hours.'
        )}
        contentClassName='sm:max-w-5xl'
      >
        <div className='space-y-4'>
          <p className='text-muted-foreground text-sm break-all'>
            {t('Frozen filters')}:{' '}
            {Object.entries(filters)
              .map(([key, value]) => `${t(key)}: ${value}`)
              .join(' · ') || t('All requests')}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Exports freeze a database snapshot when processing starts and exclude new requests after the creation cutoff. Exceeding the row, size or time limit fails explicitly instead of silently truncating.'
            )}
          </p>
          <div className='flex flex-wrap items-end gap-3'>
            <Field className='max-w-xs'>
              <FieldLabel htmlFor='export-max-rows'>
                {t('Maximum export rows')}
              </FieldLabel>
              <Input
                id='export-max-rows'
                type='number'
                min={1}
                max={100000}
                value={maxRows}
                onChange={(event) => {
                  setMaxRows(Number(event.target.value))
                  setRequestID(uuidv4())
                }}
              />
            </Field>
            <Button
              type='button'
              disabled={
                create.isPending ||
                !Number.isInteger(maxRows) ||
                maxRows < 1 ||
                maxRows > 100000
              }
              onClick={() =>
                create.mutate({
                  request_id: requestID,
                  filters,
                  max_rows: maxRows,
                })
              }
            >
              {t('Create export job')}
            </Button>
            <Button
              type='button'
              variant='outline'
              onClick={() => {
                void query.refetch()
              }}
            >
              {t('Refresh')}
            </Button>
          </div>
          {create.isSuccess && (
            <p role='status' className='text-sm'>
              {t(
                'Export job queued. Processing continues after this dialog closes.'
              )}
            </p>
          )}
          {(create.isError || download.isError) && (
            <p role='alert' className='text-destructive text-sm'>
              {t(
                'Export operation failed. Check job status and retry; an expired job requires a new export.'
              )}
            </p>
          )}
          {query.isPending && <LoadingState />}
          {query.isError && (
            <ErrorState
              onRetry={() => {
                void query.refetch()
              }}
            />
          )}
          {query.data && (
            <>
              <StaticDataTable<ExportJob>
                data={query.data.items ?? []}
                getRowKey={(row) => row.id}
                tableClassName='min-w-[800px]'
                emptyContent={t('No export jobs yet')}
                columns={[
                  {
                    id: 'time',
                    header: t('Created at / cutoff'),
                    cell: (row) => (
                      <div className='text-xs'>
                        {formatTimestamp(row.created_at)}
                        <p>{formatTimestamp(row.cutoff_at)}</p>
                      </div>
                    ),
                  },
                  {
                    id: 'status',
                    header: t('Status / error'),
                    cell: (row) => (
                      <div className='max-w-sm whitespace-pre-wrap'>
                        {t(row.status)}
                        {row.error && (
                          <p className='text-destructive text-xs'>
                            {row.error}
                          </p>
                        )}
                      </div>
                    ),
                  },
                  {
                    id: 'count',
                    header: t('Exported / matched rows'),
                    cell: (row) =>
                      `${formatNumber(row.exported_rows)} / ${formatNumber(row.total_rows)}`,
                  },
                  {
                    id: 'snapshot',
                    header: t('Snapshot time'),
                    cell: (row) => formatTimestamp(row.snapshot_at),
                  },
                  {
                    id: 'lease',
                    header: t('Worker attempts / lease expiry'),
                    cell: (row) =>
                      `${formatNumber(row.run_attempts ?? 0)} / ${row.lease_until ? formatTimestamp(row.lease_until) : t('Not applicable')}`,
                  },
                  {
                    id: 'expires',
                    header: t('Expires at'),
                    cell: (row) => formatTimestamp(row.expires_at),
                  },
                  {
                    id: 'download',
                    header: t('Actions'),
                    cell: (row) => (
                      <Button
                        type='button'
                        variant='outline'
                        disabled={
                          row.status !== 'completed' ||
                          row.expires_at <= Date.now() / 1000 ||
                          download.isPending
                        }
                        onClick={() => download.mutate(row)}
                      >
                        {t('Download CSV')}
                      </Button>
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
                <span>{formatNumber(page)}</span>
                <Button
                  variant='outline'
                  disabled={page * 20 >= query.data.total}
                  onClick={() => setPage(page + 1)}
                >
                  {t('Next')}
                </Button>
              </div>
            </>
          )}
        </div>
      </Dialog>
    </>
  )
}
