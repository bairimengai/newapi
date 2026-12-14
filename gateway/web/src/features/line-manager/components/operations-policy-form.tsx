import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import {
  policyFor,
  policyExceptions,
  setPolicy,
  type Target,
  type Section,
} from '../operations-policy'
import type { Config } from '../types'

export function OperationsPolicyForm({
  config,
  target,
  onApply,
  disabled,
}: {
  config: Config
  target?: Target
  onApply: (cfg: Config, note: string) => void
  disabled: boolean
}) {
  const { t } = useTranslation()
  const initial = policyFor(config, target)
  const [section, setSection] = useState<Section>('health')
  const [health, setHealth] = useState(initial.health)
  const [recovery, setRecovery] = useState(initial.recovery)
  const [overwrite, setOverwrite] = useState(false)
  const exceptions = policyExceptions(config, section, target)
  const numberField = (
    label: string,
    value: number,
    set: (v: number) => void,
    min: number,
    max: number,
    step = 1
  ) => (
    <label className='grid gap-1 text-sm'>
      {t(label)}
      <Input
        type='number'
        required
        min={min}
        max={max}
        step={step}
        value={Number.isFinite(value) ? value : ''}
        onChange={(e) => set(e.target.valueAsNumber)}
      />
    </label>
  )
  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const patch = section === 'health' ? { health } : { recovery }
    onApply(
      setPolicy(config, target, patch, overwrite),
      [
        target?.line_id,
        target?.alias,
        target?.channel_id,
        target?.model,
        target ? undefined : t('All models'),
        t(section === 'health' ? 'Health policy' : 'Recovery policy'),
        overwrite
          ? `${t('Overwrite individual settings')} (${exceptions.length})`
          : undefined,
      ]
        .filter(Boolean)
        .join(' · ')
    )
  }
  return (
    <form
      className='bg-muted/20 space-y-3 rounded-md border p-3'
      onSubmit={submit}
    >
      <label className='grid gap-1 text-sm'>
        {t('Policy settings')}
        <NativeSelect
          value={section}
          onChange={(e) => {
            setSection(e.target.value as Section)
            setOverwrite(false)
          }}
        >
          <NativeSelectOption value='health'>
            {t('Health policy')}
          </NativeSelectOption>
          <NativeSelectOption value='recovery'>
            {t('Recovery policy')}
          </NativeSelectOption>
        </NativeSelect>
      </label>
      <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
        {section === 'health' ? (
          <>
            {numberField(
              'Sample window (seconds)',
              health.window_seconds,
              (v) => setHealth({ ...health, window_seconds: v }),
              1,
              604800
            )}
            {numberField(
              'Minimum samples',
              health.min_samples,
              (v) => setHealth({ ...health, min_samples: v }),
              1,
              health.max_samples || 100000
            )}
            <label>
              {t('Threshold comparison')}
              <NativeSelect
                value={health.comparison}
                onChange={(e) =>
                  setHealth({
                    ...health,
                    comparison: e.target.value as typeof health.comparison,
                  })
                }
              >
                {(['success_below', 'failure_at_least'] as const).map((v) => (
                  <NativeSelectOption key={v} value={v}>
                    {t(v)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </label>
            {health.comparison === 'failure_at_least'
              ? numberField(
                  'Maximum failure ratio (0–1)',
                  health.failure_threshold,
                  (v) => setHealth({ ...health, failure_threshold: v }),
                  0,
                  1,
                  0.001
                )
              : numberField(
                  'Minimum success ratio (0–1)',
                  health.success_threshold,
                  (v) => setHealth({ ...health, success_threshold: v }),
                  0,
                  1,
                  0.001
                )}
            <label>
              {t('Automatic action')}
              <NativeSelect
                value={health.action}
                onChange={(e) =>
                  setHealth({
                    ...health,
                    action: e.target.value as typeof health.action,
                  })
                }
              >
                {(['observe', 'deprioritize', 'disable'] as const).map((v) => (
                  <NativeSelectOption key={v} value={v}>
                    {t(v)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </label>
            <label className='self-end'>
              <input
                type='checkbox'
                checked={health.instant_failure}
                onChange={(e) =>
                  setHealth({ ...health, instant_failure: e.target.checked })
                }
              />{' '}
              {t('Allow immediate failure decisions')}
            </label>
          </>
        ) : (
          <>
            <label>
              {t('Probe mode')}
              <NativeSelect
                value={recovery.enabled ? (recovery.mode ?? 'legacy') : 'off'}
                onChange={(e) =>
                  setRecovery({
                    ...recovery,
                    enabled: e.target.value !== 'off',
                    mode: e.target.value === 'inspect' ? 'inspect' : 'restore',
                    successes: Math.max(
                      1,
                      Math.min(recovery.successes, recovery.attempts)
                    ),
                  })
                }
              >
                {recovery.enabled && !recovery.mode && (
                  <NativeSelectOption value='legacy'>
                    {t('Legacy recovery')}
                  </NativeSelectOption>
                )}
                <NativeSelectOption value='off'>
                  {t('Automatic probes off')}
                </NativeSelectOption>
                <NativeSelectOption value='inspect'>
                  {t('Probe only')}
                </NativeSelectOption>
                <NativeSelectOption value='restore'>
                  {t('Restore after passing probes')}
                </NativeSelectOption>
              </NativeSelect>
            </label>
            {numberField(
              'Probe interval (seconds)',
              recovery.interval_seconds,
              (v) => setRecovery({ ...recovery, interval_seconds: v }),
              10,
              604800
            )}
            {numberField(
              'Probes per recovery round',
              recovery.attempts,
              (v) => setRecovery({ ...recovery, attempts: v }),
              1,
              100
            )}
            {numberField(
              'Required successful probes',
              recovery.successes,
              (v) => setRecovery({ ...recovery, successes: v }),
              1,
              recovery.attempts
            )}
            <label className='self-end'>
              <input
                type='checkbox'
                checked={recovery.consecutive}
                onChange={(e) =>
                  setRecovery({ ...recovery, consecutive: e.target.checked })
                }
              />{' '}
              {t('Consecutive successes')}
            </label>
          </>
        )}
      </div>
      {exceptions.length > 0 && (
        <label className='block text-sm'>
          <input
            type='checkbox'
            checked={overwrite}
            onChange={(e) => setOverwrite(e.target.checked)}
          />{' '}
          {t('Overwrite individual settings')} ({exceptions.length})
        </label>
      )}
      {target && !config.policies?.enabled && (
        <p className='text-sm'>
          {t('Applying enables scoped health policies.')}
        </p>
      )}
      <Button type='submit' className='max-w-full' disabled={disabled}>
        {t('Apply')} ·{' '}
        <span
          className='min-w-0 truncate'
          title={target?.model || target?.alias}
        >
          {target?.model || target?.alias || t('All models')}
        </span>
      </Button>
    </form>
  )
}
