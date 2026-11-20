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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Code2, Eye, Save } from 'lucide-react'
import { useState } from 'react'
import { FormProvider, useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'

import { getConfig, previewConfig, publishConfig } from '../api'
import {
  configSchema,
  type Config,
  type ConfigRevision,
  type NativeChannel,
  type Preview,
} from '../types'
import { ConfigInput } from './config-fields'
import { DiagnosticSettings } from './diagnostic-settings'
import { ExecutionSettings } from './execution-settings'
import { LineEditor } from './line-editor'
import { ModelDirectory } from './model-directory'
import { BindingEditor, PolicyEditor } from './policy-editor'
import { ProbeCostEditor } from './probe-cost-editor'
import { QuickOperations } from './quick-operations'
import { ReplaceCandidate } from './replace-candidate'
import { RoutingDesk } from './routing-desk'
import { ScopedPolicyEditor } from './scoped-policy-editor'

export function ConfigEditor(props: {
  compact?: boolean
  quickReplace?: boolean
  executionOnly?: boolean
  snapshot: ConfigRevision
  channels: NativeChannel[]
  onSaved: (value: ConfigRevision) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<Config>({
    defaultValues: props.snapshot.config,
    resolver: zodResolver(configSchema),
    mode: 'onBlur',
  })
  const probes = useWatch({ control: form.control, name: 'probes' })
  const [preview, setPreview] = useState<{
    result: Preview
    config: Config
  } | null>(null)
  const [note, setNote] = useState('')
  const [validation, setValidation] = useState<string[]>([])
  const [jsonOpen, setJsonOpen] = useState(false)
  const [json, setJson] = useState('')
  const [jsonError, setJsonError] = useState('')
  const [discard, setDiscard] = useState(false)
  const [reload, setReload] = useState(false)
  const reloadMutation = useMutation({
    mutationFn: getConfig,
    onSuccess: (snapshot) => {
      form.reset(snapshot.config)
      props.onSaved(snapshot)
      setReload(false)
      setValidation([])
    },
  })
  const previewMutation = useMutation({
    mutationFn: async (config: Config) => ({
      result: await previewConfig(config),
      config,
    }),
    onSuccess: (value) => {
      setPreview(value)
      if (props.compact) setNote(t('Quick operations'))
    },
  })
  const publishMutation = useMutation({
    mutationFn: publishConfig,
    onSuccess: (snapshot) => {
      setPreview(null)
      form.reset(snapshot.config)
      props.onSaved(snapshot)
      toast.success(
        t(
          'Line configuration saved. Check gateway loading status for cluster activation.'
        )
      )
      void queryClient.invalidateQueries({
        queryKey: ['line-manager', 'cluster'],
      })
    },
  })
  const onPreview = form.handleSubmit(
    (config) => {
      setValidation([])
      previewMutation.mutate(structuredClone(config))
    },
    () => {
      const result = configSchema.safeParse(form.getValues())
      if (!result.success) {
        setValidation(
          result.error.issues.map(
            (issue) => `${issue.path.join('.')}: ${t(issue.message)}`
          )
        )
      }
    }
  )
  const applyJson = () => {
    try {
      const parsed: unknown = JSON.parse(json)
      const result = configSchema.safeParse(parsed)
      if (!result.success) {
        setJsonError(
          result.error.issues
            .map((issue) => `${issue.path.join('.')}: ${t(issue.message)}`)
            .join('\n')
        )
        return
      }
      form.reset(result.data, { keepDefaultValues: true })
      setJsonOpen(false)
      setValidation([])
    } catch {
      setJsonError(t('Invalid JSON. Check quotes, commas and brackets.'))
    }
  }
  return (
    <FormProvider {...form}>
      <form onSubmit={onPreview} className='space-y-4'>
        {props.quickReplace && <ReplaceCandidate channels={props.channels} />}
        {props.executionOnly && <ExecutionSettings />}
        {(!props.compact || form.formState.isDirty) && (
          <div className='flex flex-wrap items-center justify-between gap-3 rounded-lg border p-3'>
            <div className='flex flex-wrap items-center gap-2'>
              {!props.compact && (
                <Badge variant='outline'>
                  {t('Revision')} {props.snapshot.revision}
                </Badge>
              )}
              {form.formState.isDirty && (
                <Badge variant='secondary'>{t('Unpublished changes')}</Badge>
              )}
            </div>
            <div className='flex flex-wrap gap-2'>
              {!props.executionOnly &&
                !props.quickReplace &&
                !props.compact && (
                  <Button
                    type='button'
                    variant='ghost'
                    onClick={() => {
                      setJson(JSON.stringify(form.getValues(), null, 2))
                      setJsonError('')
                      setJsonOpen(true)
                    }}
                  >
                    <Code2 aria-hidden='true' />
                    {t('Advanced JSON')}
                  </Button>
                )}
              <Button
                type='button'
                variant='outline'
                disabled={reloadMutation.isPending}
                onClick={() => setReload(true)}
              >
                {t('Reload published configuration')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={!form.formState.isDirty}
                onClick={() => setDiscard(true)}
              >
                {t('Discard draft')}
              </Button>
              <Button type='submit' disabled={previewMutation.isPending}>
                <Eye aria-hidden='true' />
                {previewMutation.isPending
                  ? t('Checking...')
                  : t('Preview and publish')}
              </Button>
            </div>
          </div>
        )}
        {validation.length > 0 && (
          <div
            role='alert'
            className='border-destructive/40 text-destructive rounded-lg border p-3 text-sm'
          >
            <p className='font-medium'>
              {t('Fix configuration errors before previewing')}
            </p>
            <ul className='mt-2 list-inside list-disc'>
              {[...new Set(validation)].map((message) => (
                <li key={message}>{message}</li>
              ))}
            </ul>
          </div>
        )}
        {!props.executionOnly && !props.quickReplace && (
          <Tabs
            key={props.compact ? 'compact' : 'advanced'}
            defaultValue={props.compact ? 'desk' : 'routes'}
          >
            <TabsList className='max-w-full flex-wrap justify-start gap-1 group-data-horizontal/tabs:h-auto [&>[role=tab]]:min-h-9'>
              {props.compact && (
                <>
                  <TabsTrigger value='desk'>
                    {t('Quick management')}
                  </TabsTrigger>
                  <TabsTrigger value='scoped'>
                    {t('Scoped health policies')}
                  </TabsTrigger>
                </>
              )}
              <TabsTrigger value='quick'>
                {props.compact
                  ? t('Batch edit candidates')
                  : t('Quick operations')}
              </TabsTrigger>
              <TabsTrigger value='directory'>
                {t('Model directory')}
              </TabsTrigger>
              <TabsTrigger value='routes'>{t('Lines and models')}</TabsTrigger>
              <TabsTrigger value='bindings'>{t('Bindings')}</TabsTrigger>
              <TabsTrigger value='policies'>
                {t('Health and recovery policies')}
              </TabsTrigger>
            </TabsList>
            {props.compact && (
              <>
                <TabsContent value='desk' className='space-y-4 pt-3'>
                  <fieldset className='rounded-lg border px-4 pb-4'>
                    <legend className='px-1 text-sm font-medium'>
                      {t('Global health thresholds')}
                    </legend>
                    <div className='grid gap-3 pt-2 min-[360px]:grid-cols-2 xl:grid-cols-4'>
                      <ConfigInput
                        name='health.min_samples'
                        label='Minimum samples'
                        numeric
                        min={1}
                        max={100000}
                      />
                      <ConfigInput
                        name='health.window_seconds'
                        label='Sample window (seconds)'
                        numeric
                        min={1}
                        max={604800}
                      />
                      <ConfigInput
                        name='quality.min_output_tokens'
                        label='Minimum output tokens'
                        numeric
                        min={0}
                      />
                      <ConfigInput
                        name='quality.max_output_tokens'
                        label='Maximum output tokens'
                        numeric
                        min={0}
                      />
                    </div>
                  </fieldset>
                  <RoutingDesk channels={props.channels} />
                </TabsContent>
                <TabsContent value='scoped' className='pt-3'>
                  <ScopedPolicyEditor quick />
                </TabsContent>
              </>
            )}
            <TabsContent value='quick' className='pt-3'>
              <QuickOperations
                channels={props.channels}
                revision={props.snapshot.revision}
              />
            </TabsContent>
            <TabsContent value='directory' className='pt-3'>
              <ModelDirectory channels={props.channels} />
            </TabsContent>
            <TabsContent
              value='routes'
              className='pt-3'
              keepMounted={!props.compact}
            >
              <LineEditor channels={props.channels} />
            </TabsContent>
            <TabsContent
              value='bindings'
              className='pt-3'
              keepMounted={!props.compact}
            >
              <BindingEditor />
            </TabsContent>
            <TabsContent
              value='policies'
              className='pt-3'
              keepMounted={!props.compact}
            >
              <PolicyEditor />
              <ProbeCostEditor
                value={{
                  cost_currency: probes?.cost_currency,
                  cost_contracts: probes?.cost_contracts ?? [],
                }}
                onChange={(patch) =>
                  form.setValue(
                    'probes',
                    {
                      timezone: 'Asia/Shanghai',
                      daily_calls: 1000,
                      daily_tokens: 0,
                      daily_cost_micros: 0,
                      target_daily_calls: 100,
                      target_daily_tokens: 0,
                      target_daily_cost_micros: 0,
                      max_output_tokens: 64,
                      input_token_reserve: 4096,
                      ...form.getValues('probes'),
                      ...patch,
                    },
                    { shouldDirty: true, shouldValidate: true }
                  )
                }
              />
              <ExecutionSettings />
              {!props.compact && <ScopedPolicyEditor />}
              <DiagnosticSettings />
            </TabsContent>
          </Tabs>
        )}
      </form>
      <Dialog
        open={preview !== null}
        onOpenChange={(open) => {
          if (!open && !publishMutation.isPending) setPreview(null)
        }}
        title={t('Review configuration impact')}
        description={t(
          'Publishing changes new requests only. Existing requests keep their snapshot; publishing fails if another administrator has changed the revision.'
        )}
        footer={
          <>
            <Button
              variant='outline'
              disabled={publishMutation.isPending}
              onClick={() => setPreview(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={!preview || !note.trim() || publishMutation.isPending}
              onClick={() => {
                if (preview) {
                  publishMutation.mutate({
                    expected_revision: props.snapshot.revision,
                    config: preview.config,
                    note: note.trim(),
                  })
                }
              }}
            >
              <Save aria-hidden='true' />
              {publishMutation.isPending
                ? t('Publishing...')
                : t('Publish configuration')}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <section>
            <h3 className='font-medium'>{t('Affected configuration')}</h3>
            {preview?.result.impacts.length ? (
              <ul className='mt-2 list-inside list-disc space-y-1 text-sm'>
                {[...new Set(preview.result.impacts)].map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
            ) : (
              <p className='text-muted-foreground mt-2 text-sm'>
                {t('No impact details returned')}
              </p>
            )}
          </section>
          {!!preview?.result.warnings.length && (
            <section className='rounded-lg border border-amber-500/40 p-3'>
              <h3 className='font-medium'>{t('Review warnings')}</h3>
              <ul className='mt-2 list-inside list-disc text-sm'>
                {[...new Set(preview.result.warnings)].map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
            </section>
          )}
          <Field>
            <FieldLabel htmlFor='publish-note'>{t('Change reason')}</FieldLabel>
            <Input
              id='publish-note'
              value={note}
              onChange={(event) => setNote(event.target.value)}
              placeholder={t('Example: move model a to the backup channel')}
            />
          </Field>
        </div>
      </Dialog>
      <Dialog
        open={jsonOpen}
        onOpenChange={setJsonOpen}
        title={t('Advanced configuration JSON')}
        description={t(
          'Import changes into the local draft. Validation and impact preview are still required before publishing.'
        )}
        contentClassName='sm:max-w-4xl'
        footer={
          <>
            <Button variant='outline' onClick={() => setJsonOpen(false)}>
              {t('Cancel')}
            </Button>
            <Button onClick={applyJson}>{t('Apply to draft')}</Button>
          </>
        }
      >
        <Field>
          <FieldLabel htmlFor='line-config-json'>
            {t('Configuration JSON')}
          </FieldLabel>
          <Textarea
            id='line-config-json'
            value={json}
            onChange={(event) => setJson(event.target.value)}
            className='min-h-96 font-mono text-xs'
            spellCheck={false}
          />
          {jsonError && (
            <FieldError className='whitespace-pre-wrap'>{jsonError}</FieldError>
          )}
        </Field>
      </Dialog>
      <ConfirmDialog
        open={reload}
        onOpenChange={setReload}
        title={t('Reload published configuration?')}
        desc={t(
          'Fetch the latest server revision and replace this local draft. Use this after a revision conflict.'
        )}
        isLoading={reloadMutation.isPending}
        handleConfirm={() => reloadMutation.mutate()}
      />
      <ConfirmDialog
        open={discard}
        onOpenChange={setDiscard}
        title={t('Discard unpublished changes?')}
        desc={t(
          'The draft will be replaced by the loaded published configuration.'
        )}
        handleConfirm={() => {
          form.reset(props.snapshot.config)
          setValidation([])
          setDiscard(false)
        }}
        destructive
      />
    </FormProvider>
  )
}
