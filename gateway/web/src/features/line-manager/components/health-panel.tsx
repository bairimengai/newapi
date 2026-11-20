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
import { RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { changeState, enableAutoDisabled, getStates } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import type { HealthState, StateAction } from '../types'

export function HealthPanel(props: {
  minSamples?: number
  anomalies?: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('')
  const [pending, setPending] = useState<StateAction | null>(null)
  const query = useQuery({
    queryKey: ['line-manager', 'states'],
    queryFn: getStates,
    refetchInterval: props.anomalies ? 15000 : false,
  })
  const mutation = useMutation({
    mutationFn: changeState,
    onSuccess: () => {
      setPending(null)
      void queryClient.invalidateQueries({
        queryKey: ['line-manager', 'states'],
      })
      void queryClient.invalidateQueries({
        queryKey: ['line-manager', 'incidents'],
      })
      toast.success(t('Channel state updated'))
    },
  })
  const states = (query.data ?? []).filter(
    (item) =>
      `${item.line_id ?? ''} ${item.alias ?? ''} ${item.channel_id} ${item.model} ${item.key}`
        .toLowerCase()
        .includes(search.toLowerCase()) &&
      (!status || item.status === status) &&
      (!props.anomalies ||
        item.failures > 0 ||
        item.status === 'disabled' ||
        item.status === 'deprioritized')
  )
  const autoDisabled = states.filter(
    (row) => row.status === 'disabled' && row.auto_disabled
  )
  const bulkEnable = useMutation({
    mutationFn: async (targets: HealthState[]) => {
      let enabled = 0
      let skipped = 0
      const failed: string[] = []
      for (const target of targets) {
        try {
          if (await enableAutoDisabled(target)) enabled++
          else skipped++
        } catch {
          failed.push(target.key)
        }
      }
      return { enabled, skipped, failed }
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['line-manager', 'states'] }),
        queryClient.invalidateQueries({
          queryKey: ['line-manager', 'incidents'],
        }),
      ])
    },
  })
  const actions: { value: StateAction['action']; label: string }[] = [
    { value: 'disable', label: 'Disable' },
    { value: 'enable', label: 'Enable' },
    { value: 'force', label: 'Force enable' },
    { value: 'cancel_force', label: 'Cancel force enable' },
    { value: 'probe', label: 'Probe now' },
  ]
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        description={t('Unable to load channel health states.')}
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
          'Runtime health is separate from native channel status and published routing. Only observed candidates appear here. A native-disabled or deleted channel remains unavailable.'
        )}
      </p>
      <FieldGroup className='grid items-end gap-3 sm:grid-cols-[1fr_1fr_auto]'>
        <Field>
          <FieldLabel htmlFor='health-search'>
            {t('Line, alias, channel or model')}
          </FieldLabel>
          <Input
            id='health-search'
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder={t('Search line, alias, channel ID or model')}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor='health-status'>{t('State')}</FieldLabel>
          <NativeSelect
            id='health-status'
            value={status}
            onChange={(event) => setStatus(event.target.value)}
            className='w-full'
          >
            <NativeSelectOption value=''>{t('All states')}</NativeSelectOption>
            {[...new Set((query.data ?? []).map((item) => item.status))].map(
              (value) => (
                <NativeSelectOption key={value} value={value}>
                  {t(value)}
                </NativeSelectOption>
              )
            )}
          </NativeSelect>
        </Field>
        <Button
          variant='outline'
          disabled={query.isFetching}
          onClick={() => {
            void query.refetch()
          }}
        >
          <RefreshCw aria-hidden='true' />
          {t('Refresh')}
        </Button>
      </FieldGroup>
      <Button
        disabled={!autoDisabled.length || bulkEnable.isPending}
        onClick={() => bulkEnable.mutate(autoDisabled)}
      >
        {bulkEnable.isPending
          ? t('Applying...')
          : t('Enable filtered auto-disabled items ({{total}})', {
              total: formatNumber(autoDisabled.length, locale),
            })}
      </Button>
      {bulkEnable.data && (
        <div role='status' className='text-muted-foreground text-sm'>
          {t('Enabled {{enabled}}, skipped {{skipped}}, failed {{failed}}.', {
            enabled: formatNumber(bulkEnable.data.enabled, locale),
            skipped: formatNumber(bulkEnable.data.skipped, locale),
            failed: formatNumber(bulkEnable.data.failed.length, locale),
          })}
          {bulkEnable.data.failed.length > 0 && (
            <p className='break-all'>{bulkEnable.data.failed.join(', ')}</p>
          )}
        </div>
      )}
      <StaticDataTable<HealthState>
        data={states}
        getRowKey={(row) => row.key}
        tableClassName='min-w-[980px]'
        emptyContent={t('No matching health states')}
        columns={[
          {
            id: 'target',
            header: t('Channel / model'),
            cell: (row) => (
              <div>
                <p className='font-medium'>
                  {row.line_id ||
                    `#${row.channel_id} / ${row.model || t('Whole channel')}`}
                </p>
                {row.line_id && (
                  <p className='text-xs'>
                    {t(row.scope ?? 'line')}
                    {row.alias ? ` / ${row.alias}` : ''}
                    {row.channel_id > 0 ? ` / #${row.channel_id}` : ''}
                    {row.model ? ` / ${row.model}` : ''}
                  </p>
                )}
                <p className='text-muted-foreground max-w-72 text-xs break-all'>
                  {row.key}
                </p>
              </div>
            ),
          },
          {
            id: 'status',
            header: t('State'),
            cell: (row) => <Badge variant='outline'>{t(row.status)}</Badge>,
          },
          {
            id: 'samples',
            header: t('Samples / failures'),
            cell: (row) =>
              `${formatNumber(row.samples, locale)} / ${formatNumber(row.failures, locale)}`,
          },
          {
            id: 'rate',
            header: t('Success rate'),
            cell: (row) => {
              const minimum =
                row.effective_min_samples ??
                (row.scope ? undefined : (props.minSamples ?? 20))
              return (
                <div>
                  {row.samples
                    ? `${formatNumber(row.success_rate * 100, locale)}%`
                    : t('Insufficient samples')}
                  {minimum !== undefined && row.samples < minimum && (
                    <p className='text-muted-foreground mt-1 max-w-44 text-xs'>
                      {t(
                        'Below minimum sample count; ratio thresholds are not active yet.'
                      )}
                    </p>
                  )}
                  {minimum === undefined && (
                    <p className='text-muted-foreground mt-1 max-w-44 text-xs'>
                      {t(
                        'View the effective published policy for this scoped sample threshold.'
                      )}
                    </p>
                  )}
                </div>
              )
            },
          },
          {
            id: 'reason',
            header: t('Reason'),
            cell: (row) => (
              <div className='max-w-80 text-xs break-words whitespace-pre-wrap'>
                {diagnosticLabel(t, row.reason)}
              </div>
            ),
          },
          {
            id: 'time',
            header: t('Recovery schedule'),
            cell: (row) => (
              <div className='space-y-1 text-xs'>
                <p>
                  {t('Updated')}: {formatTimestamp(row.updated_at)}
                </p>
                {row.next_probe > 0 && (
                  <p>
                    {t('Next probe')}: {formatTimestamp(row.next_probe)}
                  </p>
                )}
                {row.force_until > 0 && (
                  <p>
                    {t('Force until')}: {formatTimestamp(row.force_until)}
                  </p>
                )}
              </div>
            ),
          },
          {
            id: 'actions',
            header: t('Actions'),
            cell: (row) => (
              <div className='flex flex-wrap gap-1'>
                {actions
                  .filter(
                    (action) =>
                      action.value !== 'cancel_force' || row.force_until > 0
                  )
                  .map((action) => (
                    <Button
                      key={action.value}
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setPending({
                          key: row.key,
                          action: action.value,
                          duration_seconds: 300,
                          reason: '',
                        })
                      }
                    >
                      {t(action.label)}
                    </Button>
                  ))}
              </div>
            ),
          },
        ]}
      />
      <Dialog
        open={pending !== null}
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) setPending(null)
        }}
        title={t('Change runtime health state')}
        description={t(
          'This action is recorded in Events. Force enable bypasses health decisions for the configured duration, while native permissions and routing budgets still apply.'
        )}
        footer={
          <>
            <Button
              variant='outline'
              disabled={mutation.isPending}
              onClick={() => setPending(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={
                mutation.isPending ||
                !pending?.reason.trim() ||
                (pending.action === 'force' && pending.duration_seconds < 1)
              }
              onClick={() => {
                if (pending) mutation.mutate(pending)
              }}
            >
              {mutation.isPending ? t('Applying...') : t('Apply action')}
            </Button>
          </>
        }
      >
        {pending && (
          <FieldGroup>
            <p className='font-mono text-sm break-all'>{pending.key}</p>
            <Badge variant='outline'>
              {t(
                actions.find((action) => action.value === pending.action)
                  ?.label ?? pending.action
              )}
            </Badge>
            {pending.action === 'force' && (
              <Field>
                <FieldLabel htmlFor='force-duration'>
                  {t('Force enable duration (seconds)')}
                </FieldLabel>
                <Input
                  id='force-duration'
                  type='number'
                  min={1}
                  value={pending.duration_seconds}
                  onChange={(event) =>
                    setPending({
                      ...pending,
                      duration_seconds: Number(event.target.value),
                    })
                  }
                />
                <FieldDescription>
                  {t(
                    'Example: 300 bypasses health rejection for five minutes. Errors and attempts continue to be recorded.'
                  )}
                </FieldDescription>
              </Field>
            )}
            {pending.action === 'probe' && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'A probe sends a real upstream request and may consume tokens.'
                )}
              </p>
            )}
            <Field>
              <FieldLabel htmlFor='state-reason'>
                {t('Operation reason')}
              </FieldLabel>
              <Input
                id='state-reason'
                value={pending.reason}
                onChange={(event) =>
                  setPending({ ...pending, reason: event.target.value })
                }
              />
            </Field>
          </FieldGroup>
        )}
      </Dialog>
    </div>
  )
}
