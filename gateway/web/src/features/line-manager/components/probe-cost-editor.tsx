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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import dayjs from '@/lib/dayjs'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { readManager } from '../api'

export type ProbeCostContract = {
  channel_id: number
  model: string
  channel_fingerprint: string
  max_cost_micros: number
  reference: string
  valid_until: number
}
export type ProbeCostSettings = {
  cost_currency?: string
  cost_contracts?: ProbeCostContract[]
}

// This editor changes the parent's draft only. Publishing remains owned by the
// existing configuration preview and revision-conflict workflow.
export function ProbeCostEditor(props: {
  value: ProbeCostSettings
  onChange: (patch: ProbeCostSettings) => void
}) {
  const { t } = useTranslation()
  const [remove, setRemove] = useState<number | null>(null)
  // Contracts are capped at 1000 by the server. Preallocate local row identities
  // so external draft loads and typing do not remount focused inputs. Removing
  // a row removes its identity; newly appended rows use an unused identity.
  const [rowKeys, setRowKeys] = useState(() =>
    Array.from({ length: 1000 }, (_, index) => index)
  )
  const contracts = props.value.cost_contracts ?? []
  const update = (index: number, patch: Partial<ProbeCostContract>) => {
    props.onChange({
      cost_contracts: contracts.map((row, n) =>
        n === index ? { ...row, ...patch } : row
      ),
    })
  }
  const bind = useMutation({
    mutationFn: async (input: { index: number; channel: number }) => ({
      ...input,
      data: await readManager<{ channel_fingerprint: string }>(
        `/probes/costs/channels/${input.channel}`
      ),
    }),
    onSuccess: (result) => {
      if (contracts[result.index]?.channel_id === result.channel) {
        update(result.index, {
          channel_fingerprint: result.data.channel_fingerprint,
        })
      }
    },
  })
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <h3 className='font-medium'>{t('Supplier probe cost contracts')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'These are supplier-agreed per-call caps covering success, failure and cancellation. The gateway reserves this amount but cannot enforce how a supplier bills. Native model prices are unchanged.'
        )}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Amounts use millionths of the selected currency: 10000 means 0.01. Unknown actual costs retain their reservation until a supplier bill is verified.'
        )}
      </p>
      <Field className='max-w-xs'>
        <FieldLabel htmlFor='probe-cost-currency'>
          {t('Supplier billing currency')}
        </FieldLabel>
        <Input
          id='probe-cost-currency'
          value={props.value.cost_currency || 'USD'}
          maxLength={3}
          pattern='[A-Z]{3}'
          onChange={(event) =>
            props.onChange({ cost_currency: event.target.value.toUpperCase() })
          }
        />
      </Field>
      {contracts.map((contract, index) => (
        <fieldset
          key={rowKeys[index]}
          className='space-y-3 rounded-md border p-3'
        >
          <legend className='px-1 text-sm'>
            {t('Supplier contract')} {index + 1}
          </legend>
          <div className='grid gap-3 sm:grid-cols-2'>
            <Field>
              <FieldLabel htmlFor={`cost-channel-${index}`}>
                {t('Channel ID')}
              </FieldLabel>
              <Input
                id={`cost-channel-${index}`}
                type='number'
                min={1}
                step={1}
                value={contract.channel_id || ''}
                onChange={(event) =>
                  update(index, {
                    channel_id: Number(event.target.value),
                    channel_fingerprint: '',
                  })
                }
              />
            </Field>
            <Field>
              <FieldLabel htmlFor={`cost-model-${index}`}>
                {t('Actual model')}
              </FieldLabel>
              <Input
                id={`cost-model-${index}`}
                value={contract.model}
                maxLength={200}
                onChange={(event) =>
                  update(index, { model: event.target.value })
                }
              />
            </Field>
            <Field>
              <FieldLabel htmlFor={`cost-cap-${index}`}>
                {t('Supplier per-call cap (millionths)')}
              </FieldLabel>
              <Input
                id={`cost-cap-${index}`}
                type='number'
                min={1}
                max={1000000000000}
                step={1}
                value={contract.max_cost_micros || ''}
                onChange={(event) =>
                  update(index, { max_cost_micros: Number(event.target.value) })
                }
              />
            </Field>
            <Field>
              <FieldLabel htmlFor={`cost-expiry-${index}`}>
                {t('Contract valid until')}
              </FieldLabel>
              <Input
                id={`cost-expiry-${index}`}
                type='datetime-local'
                value={
                  contract.valid_until > 0
                    ? dayjs
                        .unix(contract.valid_until)
                        .format('YYYY-MM-DDTHH:mm')
                    : ''
                }
                onChange={(event) =>
                  update(index, {
                    valid_until: event.target.value
                      ? dayjs(event.target.value).unix()
                      : 0,
                  })
                }
              />
            </Field>
            <Field className='sm:col-span-2'>
              <FieldLabel htmlFor={`cost-reference-${index}`}>
                {t('Supplier contract evidence')}
              </FieldLabel>
              <Input
                id={`cost-reference-${index}`}
                value={contract.reference}
                maxLength={1000}
                onChange={(event) =>
                  update(index, { reference: event.target.value })
                }
              />
            </Field>
          </div>
          <p className='text-sm' role='status'>
            {contract.channel_fingerprint
              ? t('Bound to the current channel configuration')
              : t('Bind the contract to a channel before publishing')}
          </p>
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              variant='outline'
              disabled={
                !Number.isInteger(contract.channel_id) ||
                contract.channel_id < 1 ||
                bind.isPending
              }
              onClick={() =>
                bind.mutate({ index, channel: contract.channel_id })
              }
            >
              {t('Bind current channel configuration')}
            </Button>
            <Button
              type='button'
              variant='outline'
              onClick={() => setRemove(index)}
            >
              {t('Remove contract')}
            </Button>
          </div>
        </fieldset>
      ))}
      {bind.isError && (
        <p role='alert'>
          {getServerErrorMessage(
            bind.error,
            t('Unable to bind supplier contract')
          )}
        </p>
      )}
      <Button
        type='button'
        variant='outline'
        disabled={contracts.length >= 1000}
        onClick={() =>
          props.onChange({
            cost_contracts: [
              ...contracts,
              {
                channel_id: 0,
                model: '',
                channel_fingerprint: '',
                max_cost_micros: 0,
                reference: '',
                valid_until: 0,
              },
            ],
          })
        }
      >
        {t('Add supplier contract')}
      </Button>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Contract edits remain a draft until the existing impact preview and publish step. Channel credential or forwarding changes invalidate the binding.'
        )}
      </p>
      <ConfirmDialog
        open={remove !== null}
        onOpenChange={(open) => {
          if (!open) setRemove(null)
        }}
        title={t('Remove contract')}
        desc={t(
          'Probes with a configured amount budget will pause when their supplier contract is missing. This change applies after publishing.'
        )}
        confirmText={t('Remove')}
        handleConfirm={() => {
          setRowKeys((before) => [
            ...before.filter((_, index) => index !== remove),
            (before.at(-1) ?? -1) + 1,
          ])
          props.onChange({
            cost_contracts: contracts.filter((_, index) => index !== remove),
          })
          setRemove(null)
        }}
      />
    </section>
  )
}
