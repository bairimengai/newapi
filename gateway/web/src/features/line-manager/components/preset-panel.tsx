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
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatNumber } from '@/lib/format'

import {
  deletePreset,
  favoritePreset,
  getPreset,
  getPresets,
  savePreset,
  type PresetDetail,
  type RoutingPreset,
} from '../presets-api'
import { restoreRouting } from '../quick-config'
import { configSchema, type Config, type NativeChannel } from '../types'

export function PresetPanel(props: {
  revision: number
  channels: NativeChannel[]
  onApply: (config: Config) => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [visibility, setVisibility] = useState<'private' | 'admins'>('private')
  const [clientID, setClientID] = useState(() => crypto.randomUUID())
  const [detail, setDetail] = useState<PresetDetail | null>(null)
  const [includeBindings, setIncludeBindings] = useState(false)
  const [deleting, setDeleting] = useState<RoutingPreset | null>(null)
  const [error, setError] = useState('')
  const list = useQuery({
    queryKey: ['line-manager', 'presets', page],
    queryFn: () => getPresets(page),
    enabled: open,
  })
  const refresh = () => {
    void client.invalidateQueries({ queryKey: ['line-manager', 'presets'] })
  }
  const save = useMutation({
    mutationFn: savePreset,
    onSuccess: () => {
      refresh()
      setName('')
      setDescription('')
      setClientID(crypto.randomUUID())
      setError('')
    },
  })
  const favorite = useMutation({
    mutationFn: (preset: RoutingPreset) =>
      favoritePreset(preset.id, !preset.favorite),
    onSuccess: refresh,
  })
  const remove = useMutation({
    mutationFn: deletePreset,
    onSuccess: () => {
      refresh()
      setDeleting(null)
    },
  })
  const load = useMutation({
    mutationFn: getPreset,
    onSuccess: (value) => {
      setDetail(value)
      setIncludeBindings(false)
      setError('')
    },
  })
  const invalidReferences =
    detail?.routing.lines.flatMap((line) =>
      line.pools.flatMap((pool) =>
        pool.channels
          .filter(
            (candidate) =>
              !props.channels.some(
                (channel) => channel.id === candidate.id && channel.status === 1
              )
          )
          .map((candidate) => `${line.id} / ${pool.alias} / #${candidate.id}`)
      )
    ) ?? []
  return (
    <>
      <Button type='button' variant='outline' onClick={() => setOpen(true)}>
        {t('Routing presets')}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t('Routing presets')}
        description={t(
          'Save immutable routing snapshots without credentials, prices or health state. Restoring merges matching line IDs and preserves other lines.'
        )}
        contentClassName='sm:max-w-3xl'
      >
        <div className='space-y-5'>
          <section className='space-y-3 rounded-lg border p-3'>
            <h3 className='font-medium'>{t('Save current draft as preset')}</h3>
            <div className='grid gap-3 sm:grid-cols-2'>
              <Field>
                <FieldLabel htmlFor='preset-name'>
                  {t('Preset name')}
                </FieldLabel>
                <Input
                  id='preset-name'
                  value={name}
                  maxLength={120}
                  onChange={(event) => {
                    setName(event.target.value)
                    setClientID(crypto.randomUUID())
                  }}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor='preset-visibility'>
                  {t('Preset visibility')}
                </FieldLabel>
                <NativeSelect
                  id='preset-visibility'
                  value={visibility}
                  onChange={(event) => {
                    setVisibility(event.target.value as 'private' | 'admins')
                    setClientID(crypto.randomUUID())
                  }}
                >
                  <NativeSelectOption value='private'>
                    {t('Only me')}
                  </NativeSelectOption>
                  <NativeSelectOption value='admins'>
                    {t('All administrators')}
                  </NativeSelectOption>
                </NativeSelect>
              </Field>
            </div>
            <Field>
              <FieldLabel htmlFor='preset-description'>
                {t('Preset description')}
              </FieldLabel>
              <Input
                id='preset-description'
                value={description}
                maxLength={2000}
                onChange={(event) => {
                  setDescription(event.target.value)
                  setClientID(crypto.randomUUID())
                }}
              />
            </Field>
            <Button
              type='button'
              disabled={!name.trim() || save.isPending}
              onClick={() => {
                const parsed = configSchema.safeParse(form.getValues())
                if (!parsed.success) {
                  setError(t('Fix configuration errors before saving a preset'))
                  return
                }
                save.mutate({
                  name: name.trim(),
                  description,
                  visibility,
                  client_id: clientID,
                  source_revision: props.revision,
                  routing: parsed.data.routing,
                })
              }}
            >
              {t('Save preset')}
            </Button>
            {save.isSuccess && (
              <p role='status' className='text-sm'>
                {t('Preset saved. Live routing is unchanged.')}
              </p>
            )}
          </section>
          {(error || save.isError || load.isError || favorite.isError) && (
            <p role='alert' className='text-destructive text-sm'>
              {error || t('Preset operation failed. Retry or reload the list.')}
            </p>
          )}
          {list.isPending && <LoadingState />}
          {list.isError && (
            <ErrorState
              description={t('Unable to load presets')}
              onRetry={() => {
                void list.refetch()
              }}
            />
          )}
          {list.data && list.data.items.length === 0 && (
            <EmptyState title={t('No saved presets')} className='min-h-24' />
          )}
          <div className='space-y-3'>
            {[...(list.data?.items ?? [])]
              .sort((a, b) => Number(b.favorite) - Number(a.favorite))
              .map((preset) => (
                <article key={preset.id} className='rounded-lg border p-3'>
                  <div className='flex flex-wrap items-center gap-2'>
                    <h4 className='font-medium break-all'>{preset.name}</h4>
                    <Badge variant='outline'>
                      {preset.visibility === 'private'
                        ? t('Only me')
                        : t('All administrators')}
                    </Badge>
                    <span className='text-muted-foreground text-xs'>
                      {t('Owner ID')}: {preset.owner_id} ·{' '}
                      {t('Source revision')}:{' '}
                      {formatNumber(preset.source_revision)}
                    </span>
                  </div>
                  <p className='text-muted-foreground my-2 text-sm break-all'>
                    {preset.description}
                  </p>
                  <div className='flex flex-wrap gap-2'>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      aria-pressed={preset.favorite}
                      disabled={favorite.isPending}
                      onClick={() => favorite.mutate(preset)}
                    >
                      {preset.favorite
                        ? t('Remove favorite')
                        : t('Favorite preset')}
                    </Button>
                    <Button
                      type='button'
                      size='sm'
                      disabled={load.isPending}
                      onClick={() => load.mutate(preset.id)}
                    >
                      {t('Review restoration')}
                    </Button>
                    {preset.can_delete && (
                      <Button
                        type='button'
                        variant='ghost'
                        size='sm'
                        onClick={() => setDeleting(preset)}
                      >
                        {t('Delete preset')}
                      </Button>
                    )}
                  </div>
                </article>
              ))}
          </div>
          {list.data && list.data.total > 50 && (
            <div className='flex items-center justify-between gap-2'>
              <Button
                type='button'
                variant='outline'
                disabled={page === 1}
                onClick={() => setPage(page - 1)}
              >
                {t('Previous')}
              </Button>
              <span>
                {formatNumber(page)} /{' '}
                {formatNumber(Math.ceil(list.data.total / 50))}
              </span>
              <Button
                type='button'
                variant='outline'
                disabled={page * 50 >= list.data.total}
                onClick={() => setPage(page + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          )}
        </div>
      </Dialog>
      <Dialog
        open={detail !== null}
        onOpenChange={(value) => {
          if (!value) setDetail(null)
        }}
        title={t('Review preset restoration')}
        description={t(
          'This changes only the draft. Current native channel status and permissions still apply; publish after reviewing the impact.'
        )}
        footer={
          <Button
            type='button'
            disabled={!detail}
            onClick={() => {
              if (!detail) return
              try {
                props.onApply(
                  restoreRouting(
                    form.getValues(),
                    detail.routing,
                    includeBindings
                  )
                )
                setDetail(null)
                setOpen(false)
                setError('')
              } catch (cause) {
                setError(
                  cause instanceof Error
                    ? cause.message
                    : t('Invalid configuration')
                )
              }
            }}
          >
            {t('Restore to draft')}
          </Button>
        }
      >
        <div className='space-y-4'>
          <p className='break-all'>
            {detail?.preset.name} ·{' '}
            {detail?.routing.lines.map((line) => line.id).join(', ')}
          </p>
          <label className='flex items-center gap-3 text-sm'>
            <Checkbox
              checked={includeBindings}
              onCheckedChange={(checked) => setIncludeBindings(checked)}
            />
            {t('Also replace global, group and token bindings')}
          </label>
          <p className='text-muted-foreground text-sm'>
            {t(
              'By default, existing bindings are preserved. All routing lines in the preset are restored; unrelated lines remain.'
            )}
          </p>
          {invalidReferences.length > 0 && (
            <div
              role='alert'
              className='rounded-md border border-amber-500/40 p-3 text-sm'
            >
              <p>
                {t(
                  'Unavailable channel references will remain unavailable; only configured remaining candidates may be used.'
                )}
              </p>
              <ul className='mt-2 list-inside list-disc'>
                {[...new Set(invalidReferences)].map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
            </div>
          )}
          {error && (
            <p
              role='alert'
              className='text-destructive text-sm whitespace-pre-wrap'
            >
              {t(error)}
            </p>
          )}
        </div>
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(value) => {
          if (!value) setDeleting(null)
        }}
        title={t('Delete this routing preset?')}
        desc={t(
          'This removes the saved preset and its favorites. Published routing is unchanged.'
        )}
        destructive
        isLoading={remove.isPending}
        handleConfirm={() => {
          if (deleting) remove.mutate(deleting.id)
        }}
      />
    </>
  )
}
