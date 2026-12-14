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

import { Button } from '@/components/ui/button'
import { formatNumber } from '@/lib/format'

export function ManagerPagination(props: {
  page: number
  total: number
  onPage: (page: number) => void
  label: string
  pageSize?: number
  pending?: boolean
}) {
  const { t } = useTranslation()
  return (
    <nav
      aria-label={t(props.label)}
      className='flex flex-wrap items-center justify-end gap-3'
    >
      <Button
        type='button'
        variant='outline'
        disabled={props.page <= 1 || props.pending}
        onClick={() => props.onPage(props.page - 1)}
      >
        {t('Previous')}
      </Button>
      <span>
        {t('Page')} {formatNumber(props.page)} · {t('Total')}{' '}
        {formatNumber(props.total)}
      </span>
      <Button
        type='button'
        variant='outline'
        disabled={
          props.page * (props.pageSize ?? 20) >= props.total || props.pending
        }
        onClick={() => props.onPage(props.page + 1)}
      >
        {t('Next')}
      </Button>
    </nav>
  )
}
