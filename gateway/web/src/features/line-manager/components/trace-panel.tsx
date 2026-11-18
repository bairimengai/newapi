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
import type { Page, Trace } from '../types'

type Filters = {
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

export function TracePanel() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [draft, setDraft] = useState(emptyFilters)
  const [filter, setFilter] = useState(emptyFilters)
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ['line-manager', 'traces', filter, page],
    queryFn: () =>
      readManager<Page<Trace>>('/traces', {
        page,
        page_size: 20,
        ...traceParams(filter),
      }),
  })
  const exportMutation = useMutation({
    mutationFn: () => exportTraces(traceParams(filter)),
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
                header: t('Alias / line'),
                cell: (row) => (
                  <div>
                    <p className='font-medium'>{row.alias}</p>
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
                  <Badge variant={row.success ? 'outline' : 'destructive'}>
                    {row.success ? t('Success') : t('Failure')}
                  </Badge>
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
                      {formatNumber(row.input_tokens, locale)} /{' '}
                      {formatNumber(row.output_tokens, locale)}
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

function TraceDetail(props: { id: string | null; onClose: () => void }) {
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
          <div className='flex items-start justify-between gap-3'>
            <p className='font-mono text-sm break-all'>{trace.id}</p>
            <CopyButton value={trace.id} aria-label={t('Copy request ID')} />
          </div>
          <div className='bg-muted/40 grid gap-3 rounded-lg p-4 text-sm sm:grid-cols-3'>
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
              {formatNumber(trace.input_tokens, locale)} /{' '}
              {formatNumber(trace.output_tokens, locale)}
            </p>
            <p>
              {t('Response started')}:{' '}
              {trace.response_written ? t('Yes') : t('No')}
            </p>
          </div>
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
                  <span className='font-medium'>
                    {t('Channel')} #{attempt.channel_id} → {attempt.model}
                  </span>
                  <Badge variant={attempt.success ? 'outline' : 'destructive'}>
                    {attempt.success ? t('Success') : t('Failure')}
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
                      {formatNumber(attempt.input_tokens, locale)} /{' '}
                      {formatNumber(attempt.output_tokens, locale)}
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
