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
import { useTranslation } from 'react-i18next'

import { FieldGroup, FieldLegend, FieldSet } from '@/components/ui/field'

import { ConfigInput, ConfigToggle } from './config-fields'

export function AttemptBudget({ path }: { path: `routing.lines.${number}` }) {
  const { t } = useTranslation()
  return (
    <FieldSet className='rounded-lg border p-4'>
      <FieldLegend className='px-1' variant='label'>
        {t('Attempt budget')}
      </FieldLegend>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Counts include the initial request. Example: 2 attempts per model, 3 per channel, 4 per line and 6 in total; limits are never reset by switching.'
        )}
      </p>
      <FieldGroup className='grid gap-3 sm:grid-cols-3 xl:grid-cols-5'>
        <ConfigInput
          name={`${path}.budget.candidate`}
          label='Per model attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.channel`}
          label='Per channel attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.line`}
          label='Per line attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.total`}
          label='Total attempts'
          numeric
          min={0}
        />
        <ConfigInput
          name={`${path}.budget.timeout_ms`}
          label='Total timeout (ms)'
          numeric
          min={0}
        />
      </FieldGroup>
      <ConfigToggle
        name={`${path}.skip_failed_models`}
        label='Skip failed models across channels for this request'
        help='After a retryable error, skip this upstream model name on all channels and fallback lines for the rest of the request.'
      />
    </FieldSet>
  )
}
