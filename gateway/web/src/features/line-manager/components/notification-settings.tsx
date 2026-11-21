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
import { Controller, useFieldArray, useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { v4 as uuidv4 } from 'uuid'

import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'

import {
  normalizeNotificationEvent,
  notificationEventLabels,
} from '../notification-events'
import type { Config } from '../types'
import { ConfigInput, ConfigToggle, StringListInput } from './config-fields'

export function NotificationSettings() {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const eventOptions = Object.entries(notificationEventLabels).map(
    ([value, label]) => ({ value, label: t(label) })
  )
  const groups = useFieldArray({
    control: form.control,
    name: 'notifications.groups',
    keyName: 'fieldID',
  })
  return (
    <div className='space-y-4'>
      <div className='grid gap-4 sm:grid-cols-2'>
        <ConfigInput
          name='notifications.digest_seconds'
          label='Digest interval (seconds)'
          numeric
          optional
          min={0}
          max={604800}
          placeholder='21600'
        />
        <ConfigInput
          name='notifications.failure_window_seconds'
          label='Failure observation window (seconds)'
          numeric
          optional
          min={0}
          max={3600}
          placeholder='300'
        />
        <ConfigInput
          name='notifications.failure_min_requests'
          label='Minimum failed requests'
          numeric
          optional
          min={0}
          max={10000}
          placeholder='3'
        />
        <ConfigInput
          name='notifications.failure_percent'
          label='Minimum failed share (%)'
          numeric
          optional
          min={0}
          max={100}
          placeholder='50'
        />
        <Controller
          control={form.control}
          name='notifications.max_per_minute'
          render={({ field }) => (
            <Field>
              <FieldLabel htmlFor='notification-rate'>
                {t('Maximum emails per minute')}
              </FieldLabel>
              <Input
                id='notification-rate'
                type='number'
                min={0}
                max={120}
                value={field.value ?? 10}
                onChange={(event) => field.onChange(Number(event.target.value))}
              />
            </Field>
          )}
        />
      </div>
      <Controller
        control={form.control}
        name='notifications.events'
        render={({ field }) => (
          <Field>
            <FieldLabel htmlFor='notification-events'>
              {t('Default group event subscriptions')}
            </FieldLabel>
            <MultiSelect
              id='notification-events'
              options={eventOptions}
              selected={(field.value ?? []).map(normalizeNotificationEvent)}
              onChange={field.onChange}
              placeholder={t('Default group event subscriptions')}
            />
          </Field>
        )}
      />
      <p className='text-muted-foreground text-sm'>
        {t(
          'Email uses the existing native SMTP settings. Saving subscriptions does not send a test email.'
        )}{' '}
        {t(
          'Urgent service impact alerts take priority. Other events share one digest per recipient group. Empty subscriptions include all events. Zero or blank uses the displayed defaults.'
        )}
      </p>
      <div className='flex items-center justify-between gap-2'>
        <h4 className='font-medium'>{t('Notification groups')}</h4>
        <Button
          type='button'
          variant='outline'
          disabled={groups.fields.length >= 20}
          onClick={() =>
            groups.append({
              id: `group_${uuidv4().slice(0, 8)}`,
              name: '',
              enabled: true,
              recipients: [],
              events: [],
            })
          }
        >
          {t('Add notification group')}
        </Button>
      </div>
      {groups.fields.map((group, index) => (
        <section
          key={group.fieldID}
          className='space-y-3 rounded-md border p-3'
        >
          <div className='grid gap-3 sm:grid-cols-2'>
            <ConfigInput
              name={`notifications.groups.${index}.id`}
              label='Notification group ID'
            />
            <ConfigInput
              name={`notifications.groups.${index}.name`}
              label='Notification group name'
            />
            <ConfigToggle
              name={`notifications.groups.${index}.enabled`}
              label='Enable notification group'
            />
          </div>
          <Controller
            control={form.control}
            name={`notifications.groups.${index}.recipients`}
            render={({ field }) => (
              <Field>
                <FieldLabel htmlFor={`notification-group-${index}-recipients`}>
                  {t('Group alert recipients')}
                </FieldLabel>
                <StringListInput
                  id={`notification-group-${index}-recipients`}
                  value={field.value ?? []}
                  onChange={field.onChange}
                  multiline
                  placeholder='ops@example.com'
                />
              </Field>
            )}
          />
          <Controller
            control={form.control}
            name={`notifications.groups.${index}.events`}
            render={({ field }) => (
              <Field>
                <FieldLabel htmlFor={`notification-group-${index}-events`}>
                  {t('Group event subscriptions')}
                </FieldLabel>
                <MultiSelect
                  id={`notification-group-${index}-events`}
                  options={eventOptions}
                  selected={(field.value ?? []).map(normalizeNotificationEvent)}
                  onChange={field.onChange}
                  placeholder={t('Group event subscriptions')}
                />
              </Field>
            )}
          />
          <Button
            type='button'
            variant='outline'
            onClick={() => groups.remove(index)}
          >
            {t('Remove notification group')}
          </Button>
        </section>
      ))}
    </div>
  )
}
