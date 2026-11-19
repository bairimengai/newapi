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
import type { TFunction } from 'i18next'

// Health transitions store a system event followed by a reason or an operator note.
export function diagnosticLabel(t: TFunction, value?: string): string {
  if (!value) return '—'
  const split = value.indexOf(': ')
  if (split < 0) return t(value, { keySeparator: false, defaultValue: value })
  const prefix = value.slice(0, split)
  const label = t(prefix, { keySeparator: false, defaultValue: prefix })
  if (label === prefix)
    {return t(value, { keySeparator: false, defaultValue: value })}
  const detail = value.slice(split + 2)
  return `${label}: ${t(detail, { keySeparator: false, defaultValue: detail })}`
}
