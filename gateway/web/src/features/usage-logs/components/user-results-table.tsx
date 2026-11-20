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
import { flexRender, type ColumnDef } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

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
const emptyFilters = { request_id: '', alias: '' }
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
  const results = useQueries({
    queries: outcomes.map(([status], index) => {
      const params = {
        status,
        page: index === selected ? pagination.pageIndex + 1 : 1,
        page_size: index === selected ? pagination.pageSize : 1,
        user_id: userId,
        request_id: filters.request_id || undefined,
        alias: filters.alias || undefined,
      }
      return {
        queryKey: ['line-manager', 'user-results', params],
        queryFn: () => readManager<Page<Trace>>('/traces', params),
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
      traces.map(
        (trace) =>
          native.data?.[trace.id] ??
          usageLogSchema.parse({
            id: 0,
            type: 0,
            user_id: trace.user_id,
            created_at: trace.created_at,
            request_id: trace.id,
            model_name: trace.alias,
            content: trace.error || '',
          })
      ),
    [traces, native.data]
  )
  const [, label, color] = outcomes[selected]
  const columns = useMemo<ColumnDef<UsageLog>[]>(
    () =>
      commonColumns.map((column) => {
        const key =
          column.id ?? ('accessorKey' in column ? column.accessorKey : '')
        return {
          ...column,
          meta: {
            ...column.meta,
            mobileTitle: key === 'model_name',
            mobileBadge: key === 'created_at',
          },
          cell: (ctx) => {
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
    </>
  )
  const counts = (
    <div
      className='flex flex-wrap items-center gap-2'
      role='group'
      aria-label={t('Result')}
    >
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
            mobileFilterCount={
              Number(Boolean(filters.alias)) +
              Number(Boolean(filters.request_id))
            }
            actionStart={
              !mobile && (
                <span className='text-muted-foreground text-xs'>
                  {scopeNote}
                </span>
              )
            }
            hasActiveFilters={
              !!(
                draft.alias ||
                draft.request_id ||
                filters.alias ||
                filters.request_id
              )
            }
            searchLoading={query.isFetching}
            onSearch={() => {
              const next = {
                request_id: draft.request_id.trim(),
                alias: draft.alias.trim(),
              }
              if (
                next.request_id === filters.request_id &&
                next.alias === filters.alias &&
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
