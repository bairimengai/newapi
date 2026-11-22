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
import { useQueries, useQuery } from '@tanstack/react-query'
import {
  flexRender,
  type CellContext,
  type ColumnDef,
} from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { readManager } from '@/features/line-manager/api'
import { hasKnownUsage } from '@/features/line-manager/trace-diagnostics'
import type { Page, Trace } from '@/features/line-manager/types'
import { useMediaQuery } from '@/hooks'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import { usageLogSchema, type UsageLog } from '../data/schema'
import { useLogBillingSource } from '../lib/billing-source'
import { loadUserResultLogs } from '../lib/user-result-logs'
import { useCommonLogsColumns } from './columns/common-logs-columns'
import { CompactDateTimeRangePicker } from './compact-date-time-range-picker'
import { LogsFilterInput, LogsFilterToolbar } from './logs-filter-toolbar'
import { ModelBadge } from './model-badge'
import { UsageLogsMobileList } from './usage-logs-mobile-card'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const outcomes = [
  ['success', 'Request succeeded', 'success', 'bg-emerald-500'],
  ['failed', 'Request failed', 'danger', 'bg-rose-500'],
  ['interrupted', 'Interrupted', 'warning', 'bg-amber-500'],
  ['cancelled', 'Cancelled', 'neutral', 'bg-slate-400'],
  ['unknown', 'Unknown', 'neutral', 'bg-zinc-400'],
] as const
type ResultFilters = {
  request_id: string
  alias: string
  model: string
  returned_model: string
  start_time?: number
  end_time?: number
}
type ResultsPage = Page<Trace> & {
  coverage?: { attempt_filter_incomplete: boolean }
}
const emptyFilters: ResultFilters = {
  request_id: '',
  alias: '',
  model: '',
  returned_model: '',
}
function activeFilters(filters: ResultFilters) {
  return [
    filters.request_id,
    filters.alias,
    filters.model,
    filters.returned_model,
    filters.start_time != null || filters.end_time != null,
  ].filter(Boolean).length
}
const emptyRows: Trace[] = []

export function UserResultsTable({ userId }: { userId?: number }) {
  const { t } = useTranslation()
  const mobile = useMediaQuery('(max-width: 640px)')
  const [selected, setSelected] = useState(0)
  const [pagination, setPagination] = useState({
    pageIndex: 0,
    pageSize: mobile ? 20 : 100,
  })
  const [draft, setDraft] = useState(emptyFilters)
  const [filters, setFilters] = useState(emptyFilters)
  const concurrencyParams = {
    user_id: userId,
    alias: filters.alias || undefined,
    model: filters.model || undefined,
    returned_model: filters.returned_model || undefined,
  }
  const running = useQuery({
    queryKey: ['line-manager', 'concurrency', concurrencyParams],
    queryFn: () =>
      readManager<{
        current: number
        peak_1m: number
        successful_1m: number
      }>('/concurrency', concurrencyParams),
    refetchInterval: 5000,
  })
  const results = useQueries({
    queries: outcomes.map(([status], index) => {
      const params = {
        status,
        page: index === selected ? pagination.pageIndex + 1 : 1,
        page_size: index === selected ? pagination.pageSize : 1,
        user_id: userId,
        request_id: filters.request_id || undefined,
        alias: filters.alias || undefined,
        model: filters.model || undefined,
        returned_model: filters.returned_model || undefined,
        start_time: filters.start_time,
        end_time: filters.end_time,
      }
      return {
        queryKey: ['line-manager', 'user-results', params],
        queryFn: () => readManager<ResultsPage>('/traces', params),
      }
    }),
  })
  const query = results[selected]
  const traces = query.data?.items ?? emptyRows
  const { isAdminView, isRootView, viewAccess } = useLogsViewScope()
  const { sensitiveVisible } = useUsageLogsContext()
  const billingSource = useLogBillingSource(isAdminView)
  const commonColumns = useCommonLogsColumns(
    isAdminView,
    isRootView,
    billingSource
  )
  const byId = useMemo(
    () => new Map(traces.map((trace) => [trace.id, trace])),
    [traces]
  )
  const native = useQuery({
    queryKey: [
      'user-result-log-details',
      viewAccess,
      userId,
      traces.map((trace) => trace.id),
    ],
    enabled: traces.length > 0,
    queryFn: ({ signal }) =>
      loadUserResultLogs(traces, userId !== undefined, signal),
    staleTime: 30000,
  })
  const rows = useMemo(
    () =>
      traces.map((trace) => {
        const log = native.data?.[trace.id]
        // Anchor the displayed time to the same request start as the range filter.
        if (log) return { ...log, created_at: trace.created_at }
        return usageLogSchema.parse({
          id: 0,
          type: 0,
          user_id: trace.user_id,
          created_at: trace.created_at,
          request_id: trace.id,
          model_name: trace.alias,
          content: trace.error || '',
        })
      }),
    [traces, native.data]
  )
  const [, label, color] = outcomes[selected]
  const columns = useMemo<ColumnDef<UsageLog>[]>(
    () => [
      ...commonColumns.map((column) => {
        const key =
          column.id ?? ('accessorKey' in column ? column.accessorKey : '')
        return {
          ...column,
          meta: {
            ...column.meta,
            mobileTitle: key === 'model_name',
            mobileBadge: key === 'created_at',
          },
          cell: (ctx: CellContext<UsageLog, unknown>) => {
            const log = ctx.row.original
            if (key === 'created_at') {
              return (
                <div className='flex min-w-0 flex-col gap-0.5'>
                  <span className='truncate font-mono text-xs tabular-nums'>
                    {formatTimestampToDate(log.created_at)}
                  </span>
                  <StatusBadge
                    label={t(label)}
                    variant={color}
                    size='sm'
                    copyable={false}
                    className='-ml-1.5 !text-xs'
                  />
                </div>
              )
            }
            if (log.type) return flexRender(column.cell, ctx)
            const trace = byId.get(log.request_id)
            if (!trace) return '—'
            switch (key) {
              case 'user':
                return sensitiveVisible ? trace.user_id : '••••'
              case 'token_name':
                return sensitiveVisible
                  ? [
                      trace.token_id ? `#${trace.token_id}` : '',
                      trace.group_name,
                    ]
                      .filter(Boolean)
                      .join(' · ') || '—'
                  : '••••'
              case 'model_name':
                return trace.alias ? (
                  <ModelBadge modelName={trace.alias} />
                ) : (
                  '—'
                )
              case 'prompt_tokens':
                return hasKnownUsage(trace.usage_source)
                  ? `${formatNumber(trace.input_tokens)} / ${formatNumber(
                      trace.output_tokens
                    )}`
                  : '—'
              case 'use_time':
                return trace.complete_ms != null
                  ? `${formatNumber(trace.complete_ms)} ms`
                  : '—'
              case 'content':
                return (
                  <div className='text-xs break-all whitespace-normal'>
                    {trace.error && <p>{trace.error}</p>}
                    <span className='text-muted-foreground'>{trace.id}</span>
                  </div>
                )
              default:
                return '—'
            }
          },
        }
      }),
      {
        id: 'start_concurrency',
        header: t('Concurrency at request start'),
        accessorFn: (row) => byId.get(row.request_id)?.start_concurrency,
        cell: ({ getValue }) => {
          const count = getValue<number | undefined>()
          return count == null ? '—' : formatNumber(count)
        },
      },
    ],
    [commonColumns, byId, t, label, color, sensitiveVisible]
  )
  const { table } = useDataTable({
    data: rows,
    columns,
    getRowId: (row) => row.request_id,
    columnVisibilityStorageKey: `usage-logs:user-results:common-columns:${viewAccess}`,
    manualPagination: true,
    pagination,
    onPaginationChange: setPagination,
    totalCount: query.data?.total ?? 0,
    enableRowSelection: false,
  })
  const fields = (
    <>
      {(
        [
          ['request_id', 'Request ID'],
          ['alias', 'Public model alias'],
          ['model', 'Upstream model name'],
          ['returned_model', 'Returned model'],
        ] as const
      ).map(([key, label]) => (
        <LogsFilterInput
          key={key}
          aria-label={t(label)}
          placeholder={t(label)}
          value={draft[key]}
          onChange={(event) =>
            setDraft({ ...draft, [key]: event.target.value })
          }
        />
      ))}
      <CompactDateTimeRangePicker
        className='h-8'
        start={
          draft.start_time == null
            ? undefined
            : new Date(draft.start_time * 1000)
        }
        end={
          draft.end_time == null ? undefined : new Date(draft.end_time * 1000)
        }
        onChange={({ start, end }) =>
          setDraft({
            ...draft,
            start_time: start && Math.floor(start.getTime() / 1000),
            end_time: end && Math.floor(end.getTime() / 1000),
          })
        }
      />
    </>
  )
  const counts = (
    <div
      className='flex flex-wrap items-center gap-2'
      role='group'
      aria-label={t('Result')}
    >
      <span className='px-1 text-xs'>
        {t('Current concurrency')}{' '}
        <strong className='font-mono tabular-nums'>
          {running.data && !running.isError
            ? formatNumber(running.data.current)
            : '—'}
        </strong>
      </span>
      <span className='px-1 text-xs'>
        {t('Peak concurrency in the last minute')}{' '}
        <strong className='font-mono tabular-nums'>
          {running.data && !running.isError
            ? formatNumber(running.data.peak_1m)
            : '—'}
        </strong>
      </span>
      <span className='px-1 text-xs'>
        {t('Successful requests in the last minute')}{' '}
        <strong className='font-mono tabular-nums'>
          {running.data?.successful_1m != null && !running.isError
            ? formatNumber(running.data.successful_1m)
            : '—'}
        </strong>
      </span>
      {outcomes.map(([status, label, , accent], index) => (
        <Button
          key={status}
          size='sm'
          variant='outline'
          className='aria-pressed:border-primary/60 aria-pressed:bg-muted h-7 gap-2 px-2.5 text-xs font-normal'
          aria-pressed={index === selected}
          onClick={() => {
            setSelected(index)
            table.setPageIndex(0)
          }}
        >
          <span aria-hidden className={`h-3.5 w-0.5 rounded-full ${accent}`} />
          {t(label)}{' '}
          <span className='font-mono font-semibold tabular-nums'>
            {results[index].data
              ? formatNumber(results[index].data.total)
              : '—'}
          </span>
        </Button>
      ))}
    </div>
  )
  const scopeNote = t(
    'One row per Line Manager request. Gateway retries are included in its final result.'
  )
  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={query.isPending}
      isFetching={query.isFetching || native.isFetching}
      applyHeaderSize
      compactPagination={mobile}
      getColumnClassName={() => 'py-2'}
      getRowClassName={(row) =>
        byId.get(row.original.request_id)?.status === 'failed'
          ? 'bg-rose-50/40 dark:bg-rose-950/20'
          : ''
      }
      tableClassName='[&_[data-slot=table]]:text-[13px] [&_td]:text-[13px] [&_th]:text-[13px]'
      emptyTitle={t('No matching requests')}
      emptyDescription={scopeNote}
      mobile={
        <UsageLogsMobileList
          table={table}
          isLoading={query.isPending}
          logCategory='user-results'
          resultStatus={{ label, color }}
          emptyTitle={t('No matching requests')}
          emptyDescription={scopeNote}
        />
      }
      toolbar={
        <>
          <LogsFilterToolbar
            table={table}
            primaryFilters={fields}
            stats={counts}
            compactMobile
            mobilePinnedFilters={
              <p className='text-muted-foreground text-xs'>{scopeNote}</p>
            }
            mobileFilters={fields}
            mobileFilterCount={activeFilters(filters)}
            actionStart={
              !mobile && (
                <span className='text-muted-foreground text-xs'>
                  {scopeNote}
                </span>
              )
            }
            hasActiveFilters={activeFilters(draft) + activeFilters(filters) > 0}
            searchLoading={query.isFetching}
            onSearch={() => {
              if (
                draft.start_time != null &&
                draft.end_time != null &&
                draft.start_time > draft.end_time
              ) {
                toast.error(t('Start time must not be after end time.'))
                return
              }
              const next = {
                ...draft,
                model: draft.model.trim(),
                returned_model: draft.returned_model.trim(),
                request_id: draft.request_id.trim(),
                alias: draft.alias.trim(),
              }
              if (
                Object.entries(next).every(
                  ([key, value]) =>
                    filters[key as keyof ResultFilters] === value
                ) &&
                pagination.pageIndex === 0
              ) {
                if (traces.length) void native.refetch()
                results.forEach((result) => {
                  void result.refetch()
                })
              }
              setFilters(next)
              table.setPageIndex(0)
            }}
            onReset={() => {
              setDraft(emptyFilters)
              setFilters(emptyFilters)
              table.setPageIndex(0)
            }}
          />
          {results.some(
            (result) => result.data?.coverage?.attempt_filter_incomplete
          ) && (
            <p role='status' className='text-muted-foreground text-xs'>
              {t(
                'Some matching requests have expired attempt details. Attempt filters cannot include those records; narrow the time range for a complete result.'
              )}
            </p>
          )}
          {(query.isError || native.isError) && (
            <ErrorState
              onRetry={() => {
                if (query.isError) void query.refetch()
                if (native.isError) void native.refetch()
              }}
            />
          )}
        </>
      }
    />
  )
}
