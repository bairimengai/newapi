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
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getProbeBudgets,
  getProbeAttempts,
  mutateProbe,
  type ProbeAttempt,
} from '../probes-api'
import { ManagerPagination } from './manager-pagination'

export function ProbeBudgetsPanel() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [day, setDay] = useState('')
  const [scope, setScope] = useState('')
  const [page, setPage] = useState(1)
  const [attemptPage, setAttemptPage] = useState(1)
  const [status, setStatus] = useState('unknown_usage')
  const [selected, setSelected] = useState<ProbeAttempt | null>(null)
  const [tokens, setTokens] = useState('')
  const [reason, setReason] = useState('')
  const budgets = useQuery({
    queryKey: ['line-manager', 'probe-budgets', day, scope, page],
    queryFn: () =>
      getProbeBudgets({
        day: day || undefined,
        scope: scope || undefined,
        page,
        page_size: 20,
      }),
  })
  const attempts = useQuery({
    queryKey: ['line-manager', 'probe-attempts', status, attemptPage],
    queryFn: () =>
      getProbeAttempts({ status, page: attemptPage, page_size: 20 }),
  })
  const reconcile = useMutation({
    mutationFn: () =>
      mutateProbe('/reconcile', {
        id: selected?.id,
        tokens: Number(tokens),
        reason: reason.trim(),
      }),
    onSuccess: () => {
      setSelected(null)
      void client.invalidateQueries({
        queryKey: ['line-manager', 'probe-budgets'],
      })
      void client.invalidateQueries({
        queryKey: ['line-manager', 'probe-attempts'],
      })
      void client.invalidateQueries({ queryKey: ['line-manager', 'probes'] })
    },
  })
  const refresh = () => {
    void budgets.refetch()
    void attempts.refetch()
  }
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 className='font-medium'>{t('Probe budgets')}</h3>
        <Button variant='outline' onClick={refresh}>
          {t('Refresh budgets')}
        </Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Unknown usage remains reserved. Reconciliation requires verified total tokens and an audit reason; it does not enable a channel.'
        )}
      </p>
      <div className='flex flex-wrap gap-3'>
        <Field className='max-w-xs'>
          <FieldLabel htmlFor='budget-day'>{t('Budget day')}</FieldLabel>
          <Input
            id='budget-day'
            type='date'
            value={day}
            onChange={(event) => {
              setDay(event.target.value)
              setPage(1)
            }}
          />
        </Field>
        <Field className='max-w-xs'>
          <FieldLabel htmlFor='budget-scope'>{t('Budget scope')}</FieldLabel>
          <Input
            id='budget-scope'
            value={scope}
            onChange={(event) => {
              setScope(event.target.value)
              setPage(1)
            }}
          />
        </Field>
      </div>
      {budgets.isError && (
        <ErrorState
          onRetry={() => {
            void budgets.refetch()
          }}
        />
      )}
      {budgets.data && (
        <>
          <p className='text-sm'>
            {t('Budget timezone')}:{' '}
            {budgets.data.config.timezone || 'Asia/Shanghai'} ·{' '}
            {budgets.data.day}
          </p>
          {!budgets.data.strict_cost_supported && (
            <p role='status' className='text-sm'>
              {t(
                'Strict supplier cost limits are unavailable. A positive configured cost ceiling blocks probes instead of claiming a guaranteed spending cap.'
              )}
            </p>
          )}
          <StaticDataTable
            data={budgets.data.ledgers ?? []}
            getRowKey={(row) => row.id}
            emptyContent={t('No budget reservations')}
            columns={[
              { id: 'scope', header: t('Scope'), cell: (row) => t(row.scope) },
              {
                id: 'calls',
                header: t('Calls used'),
                cell: (row) => formatNumber(row.calls),
              },
              {
                id: 'tokens',
                header: t('Reserved or accounted tokens'),
                cell: (row) => formatNumber(row.tokens),
              },
              {
                id: 'unknown',
                header: t('Unknown reservations'),
                cell: (row) => formatNumber(row.unknown),
              },
              {
                id: 'remainingCalls',
                header: t('Remaining calls'),
                cell: (row) => {
                  const limit =
                    row.scope === 'global'
                      ? budgets.data.config.daily_calls
                      : budgets.data.config.target_daily_calls
                  return limit
                    ? formatNumber(Math.max(0, limit - row.calls))
                    : t('Unlimited')
                },
              },
              {
                id: 'remainingTokens',
                header: t('Remaining tokens'),
                cell: (row) => {
                  const limit =
                    row.scope === 'global'
                      ? budgets.data.config.daily_tokens
                      : budgets.data.config.target_daily_tokens
                  return limit
                    ? formatNumber(Math.max(0, limit - row.tokens))
                    : t('Unlimited')
                },
              },
            ]}
          />
          <p className='text-sm'>
            {t('Global daily limits (calls / tokens)')}:{' '}
            {budgets.data.config.daily_calls || t('Unlimited')} /{' '}
            {budgets.data.config.daily_tokens || t('Unlimited')} ·{' '}
            {t('Per-target daily limits (calls / tokens)')}:{' '}
            {budgets.data.config.target_daily_calls || t('Unlimited')} /{' '}
            {budgets.data.config.target_daily_tokens || t('Unlimited')}
          </p>
          <ManagerPagination
            label='Budget pagination'
            page={page}
            total={budgets.data.total ?? 0}
            onPage={setPage}
            pending={budgets.isFetching}
          />
        </>
      )}
      <h4 className='font-medium'>{t('Reconcile unknown probe usage')}</h4>
      <Field className='max-w-xs'>
        <FieldLabel htmlFor='probe-unknown-status'>
          {t('Reservation status')}
        </FieldLabel>
        <NativeSelect
          id='probe-unknown-status'
          value={status}
          onChange={(event) => {
            setStatus(event.target.value)
            setAttemptPage(1)
          }}
        >
          <NativeSelectOption value='unknown_usage'>
            {t('Unknown usage')}
          </NativeSelectOption>
          <NativeSelectOption value='interrupted'>
            {t('Interrupted')}
          </NativeSelectOption>
        </NativeSelect>
      </Field>
      {attempts.isError && (
        <ErrorState
          onRetry={() => {
            void attempts.refetch()
          }}
        />
      )}
      <StaticDataTable
        data={attempts.data?.items ?? []}
        getRowKey={(row) => row.id}
        emptyContent={
          attempts.isPending
            ? t('Loading...')
            : t('No unknown probe reservations')
        }
        columns={[
          {
            id: 'target',
            header: t('Configured target'),
            cell: (row) => `#${row.channel_id} / ${row.model}`,
          },
          {
            id: 'id',
            header: t('Attempt'),
            cell: (row) => <span className='break-all'>{row.id}</span>,
          },
          {
            id: 'tokens',
            header: t('Reserved / accounted tokens'),
            cell: (row) =>
              `${formatNumber(row.reserved_tokens)} / ${formatNumber(row.accounted_tokens)}`,
          },
          {
            id: 'action',
            header: t('Actions'),
            cell: (row) => (
              <Button
                variant='outline'
                onClick={() => {
                  setSelected(row)
                  setTokens('')
                  setReason('')
                  reconcile.reset()
                }}
              >
                {t('Reconcile usage')}
              </Button>
            ),
          },
        ]}
      />
      <ManagerPagination
        label='Unknown usage pagination'
        page={attemptPage}
        total={attempts.data?.total ?? 0}
        onPage={setAttemptPage}
        pending={attempts.isFetching}
      />
      <ConfirmDialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open && !reconcile.isPending) setSelected(null)
        }}
        title={t('Reconcile usage')}
        desc={t(
          'Record verified input plus output tokens. Unknown is not zero. Only confirm zero when independently verified; this updates budget accounting and preserves an audit trail.'
        )}
        confirmText={t('Confirm reconciliation')}
        isLoading={reconcile.isPending}
        disabled={
          !reason.trim() ||
          !/^\d+$/.test(tokens) ||
          !Number.isSafeInteger(Number(tokens)) ||
          Number(tokens) > 1000000000
        }
        handleConfirm={() => reconcile.mutate()}
      >
        <Field>
          <FieldLabel htmlFor='verified-probe-tokens'>
            {t('Verified total tokens')}
          </FieldLabel>
          <Input
            id='verified-probe-tokens'
            type='number'
            min={0}
            value={tokens}
            onChange={(event) => setTokens(event.target.value)}
          />
        </Field>
        <Field>
          <FieldLabel htmlFor='probe-reconcile-reason'>
            {t('Reconciliation reason')}
          </FieldLabel>
          <Input
            id='probe-reconcile-reason'
            value={reason}
            onChange={(event) => setReason(event.target.value)}
          />
        </Field>
        {reconcile.isError && (
          <p role='alert'>
            {getServerErrorMessage(reconcile.error, t('Reconciliation failed'))}
          </p>
        )}
      </ConfirmDialog>
    </section>
  )
}
