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
import { useId, useState } from 'react'
import { Controller, useFormContext, type FieldPath } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import type { Config } from '../types'

export function ConfigInput(props: {
  onValueChange?: (value: string) => void
  name: FieldPath<Config>
  label: string
  help?: string
  numeric?: boolean
  min?: number
  max?: number
  step?: string
  placeholder?: string
  optional?: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const id = useId()
  const error = form.getFieldState(props.name, form.formState).error
  return (
    <Field data-invalid={!!error}>
      <FieldLabel htmlFor={id}>{t(props.label)}</FieldLabel>
      <Input
        id={id}
        type={props.numeric ? 'number' : 'text'}
        min={props.min}
        max={props.max}
        step={props.step}
        placeholder={props.placeholder}
        aria-invalid={!!error}
        aria-describedby={props.help ? `${id}-help` : undefined}
        {...form.register(props.name, {
          onChange: props.onValueChange
            ? (e) => props.onValueChange?.(e.target.value)
            : undefined,
          valueAsNumber: props.numeric && !props.optional,
          setValueAs:
            props.numeric && props.optional
              ? (value) =>
                  value === '' || value == null ? undefined : Number(value)
              : undefined,
        })}
      />
      {props.help && (
        <FieldDescription id={`${id}-help`}>{t(props.help)}</FieldDescription>
      )}
      {error && (
        <FieldError>
          {t(
            typeof error.message === 'string' ? error.message : 'Invalid value'
          )}
        </FieldError>
      )}
    </Field>
  )
}

export function ConfigSelect(props: {
  onValueChange?: (value: string) => void
  name: FieldPath<Config>
  label: string
  options: { value: string; label: string; translate?: boolean }[]
  help?: string
  numeric?: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const id = useId()
  return (
    <Field>
      <FieldLabel htmlFor={id}>{t(props.label)}</FieldLabel>
      <NativeSelect
        id={id}
        className='w-full'
        {...form.register(props.name, {
          valueAsNumber: props.numeric,
          onChange: props.onValueChange
            ? (e) => props.onValueChange?.(e.target.value)
            : undefined,
        })}
      >
        {props.options.map((option) => (
          <NativeSelectOption key={option.value} value={option.value}>
            {option.translate === false ? option.label : t(option.label)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {props.help && <FieldDescription>{t(props.help)}</FieldDescription>}
    </Field>
  )
}

export function ConfigToggle(props: {
  name: FieldPath<Config>
  label: string
  help?: string
}) {
  const { t } = useTranslation()
  const form = useFormContext<Config>()
  const id = useId()
  return (
    <Field>
      <div className='flex min-h-9 items-center gap-3'>
        <Controller
          control={form.control}
          name={props.name}
          render={({ field }) => (
            <Checkbox
              id={id}
              checked={field.value === true}
              onCheckedChange={field.onChange}
            />
          )}
        />
        <FieldLabel htmlFor={id}>{t(props.label)}</FieldLabel>
      </div>
      {props.help && <FieldDescription>{t(props.help)}</FieldDescription>}
    </Field>
  )
}

export function StringListInput(props: {
  id: string
  value: string[]
  onChange: (value: string[]) => void
  multiline?: boolean
  placeholder?: string
}) {
  const [draft, setDraft] = useState<string | null>(null)
  const inputProps = {
    id: props.id,
    value: draft ?? props.value.join(props.multiline ? '\n' : ', '),
    onChange: (
      event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>
    ) => {
      setDraft(event.target.value)
      props.onChange(
        event.target.value
          .split(/[\n,]/)
          .map((item) => item.trim())
          .filter(Boolean)
      )
    },
    onBlur: () => setDraft(null),
    placeholder: props.placeholder,
  }
  return props.multiline ? (
    <Textarea {...inputProps} />
  ) : (
    <Input {...inputProps} />
  )
}
