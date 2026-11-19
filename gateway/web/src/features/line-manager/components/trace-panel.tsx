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
import { useMutation, useQuery } from '@tanstack/react-query'
import { Download, Search } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { CompactDateTimeRangePicker } from '@/features/usage-logs/components/compact-date-time-range-picker'
import { downloadCsv } from '@/features/usage-logs/lib/export'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { exportTraces, readManager, type TraceQuery } from '../api'
import { diagnosticSummary, hasKnownUsage } from '../trace-diagnostics'
import type { Page, Trace } from '../types'
import { AnalyticsPanel } from './analytics-panel'
import { AttemptModels } from './attempt-models'
import { ExportJobsPanel } from './export-jobs-panel'
import { NativeTaskResults } from './native-task-results'

const extraFilters = [
  ['line_id', 'Line ID'],
  ['group_name', 'Group'],
  ['revision', 'Revision'],
  ['model', 'Target model'],
  ['returned_model', 'Returned model'],
  ['upstream_request_id', 'Upstream request ID'],
  ['error_keyword', 'Error keyword'],
  ['min_first_text_ms', 'Minimum first text time (ms)'],
  ['min_complete_ms', 'Minimum completion time (ms)'],
] as const
const statuses: Record<string, string> = {
  running: 'Running',
  success: 'Request succeeded',
  failed: 'Request failed',
  interrupted: 'Interrupted',
  cancelled: 'Cancelled',
  unknown: 'Unknown',
}
const resultStates: Record<string, string> = {
  accepted: 'Task accepted; generation is not complete.',
  accepted_unpersisted: 'Task accepted; local task record is unavailable.',
  completed: 'Response completed',
  session_closed: 'Session closed',
  unknown: 'Unknown',
  execution_unknown: 'Upstream execution is uncertain',
  rejected: 'Request rejected',
}
const protocolLabels: Record<string, string> = {
  text: 'Text',
  image: 'Image',
  audio: 'Audio',
  task: 'Asynchronous task',
  realtime: 'Realtime session',
}
type Filters = Partial<
  Record<(typeof extraFilters)[number][0] | 'status', string>
> & {
  alias: string
  channel_id: string
  success: string
  request_id: string
  user_id: string
  token_id: string
  error_code: string
  start_time?: number
  end_time?: number
}
const emptyFilters: Filters = {
  alias: '',
  channel_id: '',
  success: '',
  request_id: '',
  user_id: '',
  token_id: '',
  error_code: '',
}

function traceParams(filter: Filters): TraceQuery {
  return {
    ...Object.fromEntries(
      extraFilters.map(([key]) => [key, filter[key] || undefined])
    ),
    status: filter.status || undefined,
    alias: filter.alias || undefined,
    channel_id: filter.channel_id || undefined,
    success: filter.success || undefined,
    request_id: filter.request_id || undefined,
    user_id: filter.user_id || undefined,
    token_id: filter.token_id || undefined,
    error_code: filter.error_code || undefined,
    start_time: filter.start_time,
    end_time: filter.end_time,
  }
}

export function TracePanel(
  props: { anomalies?: boolean; live?: boolean } = {}
) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [draft, setDraft] = useState(emptyFilters)
  const [filter, setFilter] = useState(emptyFilters)
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<string | null>(null)
  const [statistics, setStatistics] = useState(false)
  const params: TraceQuery = traceParams(filter)
  if (props.anomalies) params.anomalies = true
  const query = useQuery({
    queryKey: ['line-manager', 'traces', params, page],
    refetchInterval: props.live && page === 1 ? 15000 : false,
    queryFn: () =>
      readManager<
        Page<Trace> & {
          coverage?: {
            attempt_filter_incomplete: boolean
            expired_details: number
          }
        }
      >('/traces', {
        page,
        page_size: 20,
        ...params,
      }),
  })
  const exportMutation = useMutation({
    mutationFn: () => exportTraces(params),
    onSuccess: (csv) =>
      downloadCsv(
        `line-manager-traces-${new Date().toISOString().replaceAll(':', '-')}.csv`,
        [csv]
      ),
  })
  const invalidRange =
    draft.start_time !== undefined &&
    draft.end_time !== undefined &&
    draft.start_time > draft.end_time
  return (
    <div className='space-y-4'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'One request may contain several attempts. Inspect each attempt to see which channel and model failed before the final result. Prompt and response text are not stored.'
        )}
      </p>
      <form
        onSubmit={(event) => {
          event.preventDefault()
          if (invalidRange) return
          setFilter({ ...draft })
          setPage(1)
        }}
      >
        <FieldGroup className='grid items-end gap-3 sm:grid-cols-2 xl:grid-cols-[1fr_1fr_1fr_2fr_auto]'>
          <Field>
            <FieldLabel htmlFor='trace-alias'>
              {t('Public model alias')}
            </FieldLabel>
            <Input
              id='trace-alias'
              value={draft.alias}
              onChange={(event) =>
                setDraft({ ...draft, alias: event.target.value })
              }
              placeholder='a'
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='trace-channel'>{t('Channel ID')}</FieldLabel>
            <Input
              id='trace-channel'
              type='number'
              min={1}
              value={draft.channel_id}
              onChange={(event) =>
                setDraft({ ...draft, channel_id: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='trace-result'>{t('Result')}</FieldLabel>
            <NativeSelect
              id='trace-result'
              className='w-full'
              value={draft.success}
              onChange={(event) =>
                setDraft({ ...draft, success: event.target.value })
              }
            >
              <NativeSelectOption value=''>
                {t('All results')}
              </NativeSelectOption>
              <NativeSelectOption value='true'>
                {t('Success')}
              </NativeSelectOption>
              <NativeSelectOption value='false'>
                {t('Failure')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
          <Field>
            <FieldLabel htmlFor='trace-request'>{t('Request ID')}</FieldLabel>
            <Input
              id='trace-request'
              value={draft.request_id}
              onChange={(event) =>
                setDraft({ ...draft, request_id: event.target.value })
              }
            />
          </Field>
          <div className='flex flex-wrap gap-2'>
            <Button type='submit'>
              <Search aria-hidden='true' />
              {t('Search')}
            </Button>
            <Button
              type='button'
              variant='outline'
              onClick={() => {
                setDraft(emptyFilters)
                setFilter(emptyFilters)
                setPage(1)
                void query.refetch()
              }}
            >
              {t('Reset')}
            </Button>
          </div>
          <Field>
            <FieldLabel htmlFor='trace-user'>{t('User ID')}</FieldLabel>
            <Input
              id='trace-user'
              type='number'
              min={1}
              value={draft.user_id}
              onChange={(event) =>
                setDraft({ ...draft, user_id: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='trace-token'>{t('Token ID')}</FieldLabel>
            <Input
              id='trace-token'
              type='number'
              min={1}
              value={draft.token_id}
              onChange={(event) =>
                setDraft({ ...draft, token_id: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='trace-error-code'>
              {t('Error code')}
            </FieldLabel>
            <Input
              id='trace-error-code'
              value={draft.error_code}
              onChange={(event) =>
                setDraft({ ...draft, error_code: event.target.value })
              }
              placeholder='upstream_error'
            />
          </Field>
          <Field aria-labelledby='trace-time-label'>
            <FieldLabel id='trace-time-label'>
              {t('Request time range')}
            </FieldLabel>
            <CompactDateTimeRangePicker
              start={
                draft.start_time === undefined
                  ? undefined
                  : new Date(draft.start_time * 1000)
              }
              end={
                draft.end_time === undefined
                  ? undefined
                  : new Date(draft.end_time * 1000)
              }
              onChange={(range) =>
                setDraft({
                  ...draft,
                  start_time: range.start
                    ? Math.floor(range.start.getTime() / 1000)
                    : undefined,
                  end_time: range.end
                    ? Math.floor(range.end.getTime() / 1000)
                    : undefined,
                })
              }
            />
          </Field>
          {extraFilters.map(([key, label]) => (
            <Field key={key}>
              <FieldLabel htmlFor={`trace-${key}`}>{t(label)}</FieldLabel>
              <Input
                id={`trace-${key}`}
                value={draft[key] ?? ''}
                type={
                  key === 'revision' || key.startsWith('min_')
                    ? 'number'
                    : 'text'
                }
                min={0}
                onChange={(event) =>
                  setDraft({ ...draft, [key]: event.target.value })
                }
              />
            </Field>
          ))}
          <Field>
            <FieldLabel htmlFor='trace-status'>
              {t('Request status')}
            </FieldLabel>
            <NativeSelect
              id='trace-status'
              value={draft.status ?? ''}
              onChange={(event) =>
                setDraft({ ...draft, status: event.target.value })
              }
            >
              <NativeSelectOption value=''>
                {t('All results')}
              </NativeSelectOption>
              {Object.entries(statuses).map(([value, label]) => (
                <NativeSelectOption key={value} value={value}>
                  {t(label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Button
            type='button'
            variant='outline'
            disabled={
              exportMutation.isPending || query.isPending || query.isError
            }
            onClick={() => exportMutation.mutate()}
          >
            <Download aria-hidden='true' />
            {exportMutation.isPending
              ? t('Exporting...')
              : t('Export current results')}
          </Button>
        </FieldGroup>
        {invalidRange && (
          <p role='alert' className='text-destructive mt-2 text-sm'>
            {t('Start time must not be after end time.')}
          </p>
        )}
        <p className='text-muted-foreground mt-2 text-xs'>
          {t(
            'CSV export uses the applied search filters. Click Search after changing filters. Times use your browser timezone.'
          )}
        </p>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t(
            'Each CSV contains at most the latest 10,000 matching requests. Narrow the time range to export additional records.'
          )}
        </p>
      </form>
      <Button variant='outline' onClick={() => setStatistics(!statistics)}>
        {t('Request and attempt statistics')}
      </Button>
      {statistics && (
        <AnalyticsPanel
          filters={params}
          onChannel={(id) => {
            const next = { ...filter, channel_id: String(id) }
            setFilter(next)
            setDraft(next)
            setPage(1)
          }}
        />
      )}
      <ExportJobsPanel filters={params} />
      {query.data?.coverage?.attempt_filter_incomplete && (
        <p role='status' className='text-sm'>
          {t(
            'Some matching requests have expired attempt details. Attempt filters cannot include those records; narrow the time range for a complete result.'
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
          <StaticDataTable<Trace>
            data={query.data.items ?? []}
            getRowKey={(row) => row.id}
            tableClassName='min-w-[1000px]'
            emptyContent={t('No matching requests')}
            columns={[
              {
                id: 'request',
                header: t('Request'),
                cell: (row) => (
                  <div className='max-w-64'>
                    <Button
                      variant='link'
                      className='h-auto max-w-full justify-start p-0 font-mono text-xs'
                      onClick={() => setSelected(row.id)}
                    >
                      <span className='truncate'>{row.id}</span>
                    </Button>
                    <p className='text-muted-foreground text-xs'>
                      {formatTimestamp(row.created_at)}
                    </p>
                  </div>
                ),
              },
              {
                id: 'route',
                header: props.anomalies
                  ? t('Public model alias')
                  : t('Alias / line'),
                cell: (row) => (
                  <div>
                    <p className='font-medium'>
                      {row.alias || t('Not recorded')}
                    </p>
                    {props.anomalies && <AttemptModels row={row} />}
                    <p className='text-muted-foreground text-xs'>
                      {row.line_id} · v{row.revision}
                    </p>
                  </div>
                ),
              },
              {
                id: 'result',
                header: t('Result'),
                cell: (row) => (
                  <div className='flex flex-wrap gap-1'>
                    <Badge variant={row.success ? 'outline' : 'destructive'}>
                      {t(
                        statuses[row.status ?? ''] ||
                          (row.success ? 'Request succeeded' : 'Request failed')
                      )}
                    </Badge>{' '}
                    {row.success && row.quality === 'failure' && (
                      <Badge variant='warning'>
                        {t('Quality check failed')}
                      </Badge>
                    )}
                  </div>
                ),
              },
              {
                id: 'attempts',
                header: t('Attempts / failures'),
                cell: (row) =>
                  `${formatNumber(row.attempts_count, locale)} / ${formatNumber(row.failures_count, locale)}`,
              },
              {
                id: 'timing',
                header: t('First packet / first text / completion'),
                cell: (row) => (
                  <div className='space-y-1 text-xs whitespace-nowrap'>
                    <p>
                      {t('First packet')}:{' '}
                      {row.first_packet_ms === null
                        ? t('Not observed')
                        : `${formatNumber(row.first_packet_ms, locale)} ms`}
                    </p>
                    <p>
                      {t('First text')}:{' '}
                      {row.first_text_ms === null
                        ? t('Not applicable')
                        : `${formatNumber(row.first_text_ms, locale)} ms`}
                    </p>
                    <p>
                      {t('Completion')}: {formatNumber(row.complete_ms, locale)}{' '}
                      ms
                    </p>
                  </div>
                ),
              },
              {
                id: 'usage',
                header: t('Input / output tokens'),
                cell: (row) => (
                  <div>
                    <p>
                      {!hasKnownUsage(row.usage_source)
                        ? t('Unknown')
                        : `${formatNumber(row.input_tokens, locale)} / ${formatNumber(row.output_tokens, locale)}`}
                    </p>
                    <p className='text-muted-foreground text-xs'>
                      {t(row.usage_source || 'unknown')}
                    </p>
                  </div>
                ),
              },
              {
                id: 'error',
                header: t('Final error'),
                cell: (row) => (
                  <p className='max-w-72 text-xs break-words whitespace-pre-wrap'>
                    {row.error || '—'}
                  </p>
                ),
              },
            ]}
          />
          <div className='flex flex-wrap items-center justify-end gap-3'>
            <span className='text-muted-foreground text-sm'>
              {t('Total')}: {formatNumber(query.data.total, locale)}
            </span>
            <Button
              variant='outline'
              disabled={page <= 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous')}
            </Button>
            <span>{page}</span>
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
      <TraceDetail id={selected} onClose={() => setSelected(null)} />
    </div>
  )
}

export function TraceDetail(props: { id: string | null; onClose: () => void }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const query = useQuery({
    queryKey: ['line-manager', 'trace', props.id],
    queryFn: () =>
      readManager<Trace>(`/traces/${encodeURIComponent(props.id ?? '')}`),
    enabled: props.id !== null,
  })
  const trace = query.data
  return (
    <Dialog
      open={props.id !== null}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Request attempt details')}
      description={t(
        'First packet is the first upstream response data; first text is the first usable text delta. Non-streaming first text is not applicable.'
      )}
      contentClassName='sm:max-w-5xl'
      footer={
        <Button variant='outline' onClick={props.onClose}>
          {t('Close')}
        </Button>
      }
    >
      {query.isPending && <LoadingState />}
      {query.isError && (
        <ErrorState
          onRetry={() => {
            void query.refetch()
          }}
        />
      )}
      {trace && (
        <div className='space-y-4'>
          <div className='flex flex-wrap items-start justify-between gap-3'>
            <p className='min-w-0 flex-1 font-mono text-sm break-all'>
              {trace.id}
            </p>
            <CopyButton value={trace.id} aria-label={t('Copy request ID')} />
            <CopyButton
              value={diagnosticSummary(trace)}
              aria-label={t('Copy diagnostic summary')}
              size='sm'
              variant='outline'
            >
              {t('Copy diagnostic summary')}
            </CopyButton>
          </div>
          <div className='bg-muted/40 grid gap-3 rounded-lg p-4 text-sm sm:grid-cols-3'>
            <p>
              {t('Request status')}:{' '}
              {t(statuses[trace.status ?? ''] || 'Unknown')}
            </p>
            <p>
              {t('Group')}: {trace.group_name || t('Not recorded')}
            </p>
            <p>
              {t('Binding source')}: {t(trace.binding_source || 'Not recorded')}
            </p>
            <p>
              {t('Actual line')}: {trace.actual_line_id || t('Not recorded')}
            </p>
            <p>
              {t('User / token')}: {trace.user_id} / {trace.token_id}
            </p>
            <p>
              {t('Alias / line')}: {trace.alias} / {trace.line_id}
            </p>
            <p>
              {t('Revision')}: {trace.revision}
            </p>
            <p>
              {t('Attempts / failures')}: {trace.attempts_count} /{' '}
              {trace.failures_count}
            </p>
            <p>
              {t('Input / output tokens')}:{' '}
              {hasKnownUsage(trace.usage_source)
                ? `${formatNumber(trace.input_tokens, locale)} / ${formatNumber(trace.output_tokens, locale)}`
                : t('Unknown')}
            </p>
            <p>
              {t('Response started')}:{' '}
              {trace.response_written ? t('Yes') : t('No')}
            </p>
          </div>
          <NativeBilling id={trace.id} />
          {trace.attempts?.some((attempt) => attempt.protocol === 'task') && (
            <NativeTaskResults key={trace.id} id={trace.id} />
          )}
          {trace.details_expired && (
            <p role='status'>
              {t(
                'Attempt details have expired under the diagnostic retention policy.'
              )}
            </p>
          )}
          {trace.error && (
            <p
              role='alert'
              className='text-destructive text-sm break-words whitespace-pre-wrap'
            >
              {trace.error}
            </p>
          )}
          <ol className='space-y-3'>
            {(trace.attempts ?? []).map((attempt) => (
              <li
                key={attempt.number}
                className='space-y-3 rounded-lg border p-4'
              >
                <div className='flex flex-wrap items-center gap-2'>
                  <Badge variant='secondary'>#{attempt.number}</Badge>
                  <Badge variant='outline'>
                    {t(attempt.phase || 'unknown')}
                  </Badge>
                  <span className='font-medium'>
                    {t('Channel')} #{attempt.channel_id} ·{' '}
                    {t('Upstream request model')} ·{' '}
                    {attempt.model || t('Not recorded')}
                  </span>
                  <Badge
                    variant={attempt.success ? 'outline' : 'destructive'}
                    className='h-auto max-w-full text-left whitespace-normal'
                  >
                    {t(
                      resultStates[attempt.result_state ?? ''] ||
                        (attempt.success
                          ? 'Request succeeded'
                          : 'Request failed')
                    )}
                  </Badge>
                  <span className='text-muted-foreground text-xs'>
                    HTTP {attempt.status} · {attempt.line_id}
                  </span>
                  {attempt.started_ms !== undefined && (
                    <span className='text-muted-foreground text-xs'>
                      {t('Started after')}:{' '}
                      {formatNumber(attempt.started_ms, locale)} ms
                    </span>
                  )}
                </div>
                <dl className='grid gap-2 text-sm sm:grid-cols-3'>
                  {(
                    [
                      ['Channel name', attempt.channel_name],
                      ['Returned model', attempt.returned_model],
                      ['Upstream request ID', attempt.upstream_request_id],
                      ['Upstream status', attempt.upstream_status || undefined],
                      [
                        'Selection reason',
                        t(attempt.selection_reason || 'Not recorded'),
                      ],
                      [
                        'Protocol',
                        protocolLabels[attempt.protocol ?? '']
                          ? t(protocolLabels[attempt.protocol ?? ''])
                          : undefined,
                      ],
                      ['Native task ID', attempt.task_id],
                      ['Upstream task ID', attempt.upstream_task_id],
                    ] as const
                  ).map(([label, value]) => (
                    <div key={label}>
                      <dt className='text-muted-foreground'>{t(label)}</dt>
                      <dd className='break-all'>
                        {value || t('Not recorded')}
                      </dd>
                    </div>
                  ))}
                  {attempt.protocol === 'realtime' && (
                    <div>
                      <dt className='text-muted-foreground'>
                        {t('Upstream session established')}
                      </dt>
                      <dd>
                        {attempt.session_established ? t('Yes') : t('No')}
                      </dd>
                    </div>
                  )}
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('First packet')}
                    </dt>
                    <dd>
                      {attempt.first_packet_ms === null
                        ? t('Not observed')
                        : `${formatNumber(attempt.first_packet_ms, locale)} ms`}
                    </dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>{t('First text')}</dt>
                    <dd>
                      {attempt.first_text_ms === null
                        ? t('Not applicable')
                        : `${formatNumber(attempt.first_text_ms, locale)} ms`}
                    </dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>{t('Completion')}</dt>
                    <dd>{formatNumber(attempt.elapsed_ms, locale)} ms</dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Input / output tokens')}
                    </dt>
                    <dd>
                      {hasKnownUsage(attempt.usage_source)
                        ? `${formatNumber(attempt.input_tokens, locale)} / ${formatNumber(attempt.output_tokens, locale)}`
                        : t('Unknown')}
                    </dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Usage source')}
                    </dt>
                    <dd>{t(attempt.usage_source || 'unknown')}</dd>
                  </div>
                  <div>
                    <dt className='text-muted-foreground'>
                      {t('Quality result')}
                    </dt>
                    <dd>
                      {t(attempt.quality || 'unknown')}
                      {attempt.quality_reason && (
                        <p className='text-muted-foreground mt-1 text-xs'>
                          {t(attempt.quality_reason)}
                        </p>
                      )}
                    </dd>
                  </div>
                </dl>
                {attempt.error && (
                  <div className='bg-destructive/5 text-destructive rounded-md p-3 text-sm break-words whitespace-pre-wrap'>
                    <span className='font-mono'>{attempt.error_code}</span>
                    <p>{attempt.error}</p>
                  </div>
                )}
                {attempt.response_written && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Response bytes were already sent. The gateway cannot safely replay this attempt.'
                    )}
                  </p>
                )}
              </li>
            ))}
          </ol>
        </div>
      )}
    </Dialog>
  )
}

function NativeBilling({ id }: { id: string }) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['line-manager', 'billing', id],
    queryFn: () =>
      readManager<{
        status: string
        items: { id: number; quota: number; model_name: string }[]
      }>(`/traces/${encodeURIComponent(id)}/billing`),
  })
  if (query.isPending) return <p>{t('Loading billing records...')}</p>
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
    <div className='rounded-lg border p-3 text-sm'>
      <p className='font-medium'>{t('Native billing records')}</p>
      {query.data?.status === 'linked' ? (
        <ul>
          {query.data.items.map((item) => (
            <li key={item.id}>
              #{item.id} · {item.model_name} · {t('Quota')}: {item.quota}
            </li>
          ))}
        </ul>
      ) : (
        <p className='text-muted-foreground'>
          {t(
            'Billing is pending, unavailable or not recorded. This does not mean zero cost.'
          )}
        </p>
      )}
    </div>
  )
}
