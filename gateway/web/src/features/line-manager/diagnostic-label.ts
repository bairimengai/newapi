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
  const label = (key: string) =>
    t(key, { keySeparator: false, defaultValue: key })
  return value
    .split('; ')
    .map((part) => {
      const administrator = /^quick publish by administrator #(\d+)$/i.exec(
        part
      )
      if (administrator) {
        return t('Quick publish by administrator #{{id}}', {
          id: administrator[1],
        })
      }
      const action =
        /^(enable_auto|disable_selected|probe_disabled|probe_auto) by administrator #(\d+)$/.exec(
          part
        )
      if (action) {
        return t('Administrator #{{id}} · {{action}}', {
          id: action[2],
          action: label(action[1]),
        })
      }
      const split = part.indexOf(': ')
      if (split < 0) return label(part)
      const prefix = part.slice(0, split)
      if (label(prefix) === prefix) return label(part)
      return `${label(prefix)}: ${label(part.slice(split + 2))}`
    })
    .join('; ')
}
