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

import { diagnosticLabel } from '../diagnostic-label'

function record(value: unknown): Record<string, unknown> {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as Record<string, unknown>
  }
  return {}
}

export function EventEvidence({ detail }: { detail: string }) {
  const { t } = useTranslation()
  let evidence: Record<string, unknown>
  try {
    evidence = record(JSON.parse(detail))
  } catch {
    return <span>{diagnosticLabel(t, detail)}</span>
  }
  const fields: [string, string, string][] = []
  const add = (label: string, value: unknown, key = label) => {
    if ((typeof value === 'string' && value) || typeof value === 'number') {
      fields.push([key, label, String(value)])
    }
  }
  for (const [field, label] of [
    ['before', 'Previous state'],
    ['after', 'Current state'],
    ['reason', 'Reason'],
  ]) {
    const value = evidence[field]
    if (typeof value === 'string') add(label, diagnosticLabel(t, value))
  }
  add('Valid samples', evidence.valid_samples)
  add('Successes', evidence.successes)
  add('Failures', evidence.failures)
  if (Array.isArray(evidence.affected)) {
    add('Affected routes', evidence.affected.join('、'))
  }
  for (const [field, label] of [
    ['previous', 'Previous candidate'],
    ['current', 'Current candidate'],
  ]) {
    const attempt = record(evidence[field])
    if (typeof attempt.channel_id !== 'number') continue
    add(
      label,
      [attempt.line_id, attempt.alias, `#${attempt.channel_id}`, attempt.model]
        .filter(Boolean)
        .join(' / ')
    )
    if (typeof attempt.selection_reason === 'string') {
      add(
        'Selection reason',
        diagnosticLabel(t, attempt.selection_reason),
        `${field  }-reason`
      )
    }
    add('Error', attempt.error, `${field}-error`)
  }
  add('Details', evidence.statement)
  add('Details', evidence.response_boundary, 'response_boundary')
  return (
    <div className='space-y-1'>
      {fields.map(([key, label, value]) => (
        <div key={key}>
          <strong>{t(label)}</strong> {value}
        </div>
      ))}
      <details open={fields.length === 0}>
        <summary className='text-muted-foreground cursor-pointer'>
          {t('Original event record')}
        </summary>
        <pre className='break-all whitespace-pre-wrap'>{detail}</pre>
      </details>
    </div>
  )
}
