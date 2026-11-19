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
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { readManager } from '../api'
import { diagnosticLabel } from '../diagnostic-label'
import { mutateProbe } from '../probes-api'
import { ManagerPagination } from './manager-pagination'

type Attempt = {
  id: string
  channel_id: number
  model: string
  status: string
  cost_currency: string
  accounted_cost_micros: number
  reserved_cost_micros: number
}
type Hold = { id: string; blocked_at: number; cause_attempt_id: string }
type Review = {
  id: number
  action: string
  attempt_id: string
  contract_id: string
  reason: string
  created_at: number
  cost_micros: number
  currency: string
}
type Ledger = {
  id: string
  scope: string
  cost_currency: string
  cost_micros: number
}
type Page<T> = { items: T[]; total: number }
type Action =
  | { kind: 'bill'; attempt: Attempt }
  | { kind: 'release'; hold: Hold }

export function ProbeCostPanel() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const [view, setView] = useState('reservations')
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<Action | null>(null)
  const [amount, setAmount] = useState('')
  const [reason, setReason] = useState('')
  const attempts = useQuery({
    queryKey: ['line-manager', 'probe-costs', 'attempts', page],
    queryFn: () =>
      readManager<Page<Attempt>>('/probes/attempts', {
        cost_status: 'reserved',
        page,
        page_size: 20,
      }),
    enabled: view === 'reservations',
  })
  const holds = useQuery({
    queryKey: ['line-manager', 'probe-costs', 'holds', page],
    queryFn: () =>
      readManager<Page<Hold>>('/probes/costs/holds', { page, page_size: 20 }),
    enabled: view === 'holds',
  })
  const reviews = useQuery({
    queryKey: ['line-manager', 'probe-costs', 'reviews', page],
    queryFn: () =>
      readManager<Page<Review>>('/probes/costs/reviews', {
        page,
        page_size: 20,
      }),
    enabled: view === 'reviews',
  })
  const budgets = useQuery({
    queryKey: ['line-manager', 'probe-costs', 'budgets', page],
    queryFn: () =>
      readManager<{ ledgers: Ledger[]; total: number; day: string }>(
        '/probes/budgets',
        { page, page_size: 20 }
      ),
    enabled: view === 'budgets',
  })
  const current =
    { reservations: attempts, holds, reviews, budgets }[view] ?? attempts
  const operation = useMutation({
    mutationFn: () => {
      if (selected?.kind === 'bill') {
        return mutateProbe('/costs/reconcile', {
          id: selected.attempt.id,
          cost_micros: Number(amount),
          currency: selected.attempt.cost_currency,
          reason: reason.trim(),
        })
      }
      return mutateProbe('/costs/release', {
        id: selected?.hold.id,
        reason: reason.trim(),
      })
    },
    onSuccess: () => {
      setSelected(null)
      void client.invalidateQueries({
        queryKey: ['line-manager', 'probe-costs'],
      })
      void client.invalidateQueries({
        queryKey: ['line-manager', 'probe-budgets'],
      })
    },
  })
  // Native currency helpers convert wallet units/display currency and round to
  // cents. Supplier contract accounting must keep its own currency and 6 digits.
  const cost = (value: number, currency: string) =>
    currency
      ? `${currency} ${new Intl.NumberFormat(locale, { maximumFractionDigits: 6 }).format(value / 1000000)}`
      : t('Not recorded')
  const choose = (action: Action) => {
    setSelected(action)
    setAmount('')
    setReason('')
    operation.reset()
  }
  const invalidAmount =
    !/^\d+$/.test(amount) ||
    !Number.isSafeInteger(Number(amount)) ||
    Number(amount) > 1000000000000
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 className='font-medium'>{t('Supplier probe cost accounting')}</h3>
        <Button
          type='button'
          variant='outline'
          disabled={current.isFetching}
          onClick={() => {
            void current.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Unknown actual costs retain the supplier-agreed cap. Verify a supplier bill to release unused reservations. A reported charge above the cap suspends that contract until an audited review.'
        )}
      </p>
      <Field className='max-w-sm'>
        <FieldLabel htmlFor='probe-cost-view'>{t('Cost records')}</FieldLabel>
        <NativeSelect
          id='probe-cost-view'
          value={view}
          onChange={(event) => {
            setView(event.target.value)
            setPage(1)
          }}
        >
          <NativeSelectOption value='reservations'>
            {t('Unverified supplier costs')}
          </NativeSelectOption>
          <NativeSelectOption value='budgets'>
            {t('Cost budget totals')}
          </NativeSelectOption>
          <NativeSelectOption value='holds'>
            {t('Suspended supplier contracts')}
          </NativeSelectOption>
          <NativeSelectOption value='reviews'>
            {t('Cost review history')}
          </NativeSelectOption>
        </NativeSelect>
      </Field>
      {current.isError && (
        <ErrorState
          onRetry={() => {
            void current.refetch()
          }}
        />
      )}
      {view === 'reservations' && (
        <StaticDataTable
          data={attempts.data?.items ?? []}
          getRowKey={(row) => row.id}
          emptyContent={
            attempts.isPending
              ? t('Loading...')
              : t('No unverified supplier costs')
          }
          columns={[
            {
              id: 'target',
              header: t('Configured target'),
              cell: (row) => `#${row.channel_id} / ${row.model}`,
            },
            {
              id: 'attempt',
              header: t('Attempt'),
              cell: (row) => <span className='break-all'>{row.id}</span>,
            },
            {
              id: 'amount',
              header: t('Reserved supplier cost'),
              cell: (row) => cost(row.accounted_cost_micros, row.cost_currency),
            },
            {
              id: 'action',
              header: t('Actions'),
              cell: (row) => (
                <Button
                  type='button'
                  variant='outline'
                  disabled={row.status === 'reserved'}
                  onClick={() => choose({ kind: 'bill', attempt: row })}
                >
                  {t('Verify supplier bill')}
                </Button>
              ),
            },
          ]}
        />
      )}
      {view === 'holds' && (
        <StaticDataTable
          data={holds.data?.items ?? []}
          getRowKey={(row) => row.id}
          emptyContent={
            holds.isPending
              ? t('Loading...')
              : t('No suspended supplier contracts')
          }
          columns={[
            {
              id: 'contract',
              header: t('Supplier contract'),
              cell: (row) => <span className='break-all'>{row.id}</span>,
            },
            {
              id: 'cause',
              header: t('Attempt'),
              cell: (row) => (
                <span className='break-all'>{row.cause_attempt_id}</span>
              ),
            },
            {
              id: 'time',
              header: t('Time'),
              cell: (row) => formatTimestamp(row.blocked_at),
            },
            {
              id: 'action',
              header: t('Actions'),
              cell: (row) => (
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => choose({ kind: 'release', hold: row })}
                >
                  {t('Release cost suspension')}
                </Button>
              ),
            },
          ]}
        />
      )}
      {view === 'reviews' && (
        <StaticDataTable
          data={reviews.data?.items ?? []}
          getRowKey={(row) => String(row.id)}
          emptyContent={
            reviews.isPending ? t('Loading...') : t('No cost reviews')
          }
          columns={[
            {
              id: 'action',
              header: t('Action'),
              cell: (row) =>
                row.action === 'supplier_bill'
                  ? t('Verify supplier bill')
                  : t('Release cost suspension'),
            },
            {
              id: 'amount',
              header: t('Verified supplier cost'),
              cell: (row) => cost(row.cost_micros, row.currency),
            },
            {
              id: 'reason',
              header: t('Reason'),
              cell: (row) => (
                <span className='break-words'>
                  {diagnosticLabel(t, row.reason)}
                </span>
              ),
            },
            {
              id: 'time',
              header: t('Time'),
              cell: (row) => formatTimestamp(row.created_at),
            },
          ]}
        />
      )}
      {view === 'budgets' && (
        <>
          <p className='text-sm'>{budgets.data?.day}</p>
          <StaticDataTable
            data={budgets.data?.ledgers ?? []}
            getRowKey={(row) => row.id}
            emptyContent={
              budgets.isPending ? t('Loading...') : t('No budget reservations')
            }
            columns={[
              { id: 'scope', header: t('Scope'), cell: (row) => t(row.scope) },
              {
                id: 'amount',
                header: t('Reserved or verified supplier cost'),
                cell: (row) => cost(row.cost_micros, row.cost_currency),
              },
            ]}
          />
        </>
      )}
      <ManagerPagination
        label='Supplier cost pagination'
        page={page}
        total={current.data?.total ?? 0}
        onPage={setPage}
        pending={current.isFetching}
      />
      <ConfirmDialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open && !operation.isPending) setSelected(null)
        }}
        title={
          selected?.kind === 'bill'
            ? t('Verify supplier bill')
            : t('Release cost suspension')
        }
        desc={
          selected?.kind === 'bill'
            ? t(
                'Enter the actual billed amount in millionths of the original currency, including overcharges. Zero requires independent verification. This does not change native user billing.'
              )
            : t(
                'Only resume after reviewing the supplier charge and confirming the contract cap. The previous overcharge and this review remain in history.'
              )
        }
        confirmText={t('Confirm')}
        isLoading={operation.isPending}
        disabled={
          !reason.trim() ||
          reason.length > 1000 ||
          (selected?.kind === 'bill' && invalidAmount)
        }
        handleConfirm={() => operation.mutate()}
      >
        {selected?.kind === 'bill' && (
          <Field>
            <FieldLabel htmlFor='probe-verified-cost'>
              {t('Verified supplier cost (millionths)')} ·{' '}
              {selected.attempt.cost_currency}
            </FieldLabel>
            <Input
              id='probe-verified-cost'
              type='number'
              min={0}
              max={1000000000000}
              step={1}
              value={amount}
              onChange={(event) => setAmount(event.target.value)}
            />
            <p className='text-sm'>
              {cost(Number(amount), selected.attempt.cost_currency)}
            </p>
          </Field>
        )}
        <Field>
          <FieldLabel htmlFor='probe-cost-reason'>
            {t('Supplier bill or review evidence')}
          </FieldLabel>
          <Input
            id='probe-cost-reason'
            value={reason}
            maxLength={1000}
            onChange={(event) => setReason(event.target.value)}
          />
        </Field>
        {operation.isError && (
          <p role='alert'>
            {getServerErrorMessage(operation.error, t('Cost review failed'))}
          </p>
        )}
      </ConfirmDialog>
    </section>
  )
}
