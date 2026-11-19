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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { readManager } from '../api'

type PolicyWindow = {
  id: string
  key: string
  epoch: number
  archived_at: number
}
export function PolicyWindowsPanel() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState('')
  const [key, setKey] = useState('')
  const query = useQuery({
    queryKey: ['line-manager', 'policy-windows', key],
    queryFn: () => readManager<PolicyWindow[]>('/policies/windows', { key }),
    enabled: open,
  })
  return (
    <section className='space-y-3 rounded-lg border p-4'>
      <Button
        variant='outline'
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {t('Archived health windows')}
      </Button>
      {open && (
        <>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Shows the latest 200 archived health windows. Rule changes create new sample windows without clearing existing penalties.'
            )}
          </p>
          <form
            className='flex flex-wrap gap-2'
            onSubmit={(event) => {
              event.preventDefault()
              setKey(draft.trim())
            }}
          >
            <Input
              aria-label={t('Exact health entity key')}
              placeholder={t('Exact health entity key')}
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              className='max-w-lg'
            />
            <Button type='submit'>{t('Search')}</Button>
            <Button
              type='button'
              variant='outline'
              onClick={() => {
                void query.refetch()
              }}
            >
              {t('Refresh')}
            </Button>
          </form>
          {query.isPending && <LoadingState />}
          {query.isError && (
            <ErrorState
              onRetry={() => {
                void query.refetch()
              }}
            />
          )}
          {query.data && (
            <StaticDataTable
              data={query.data}
              getRowKey={(row) => row.id}
              emptyContent={t('No archived health windows')}
              columns={[
                {
                  id: 'entity',
                  header: t('Health entity'),
                  cell: (row) => (
                    <p className='max-w-xl text-xs break-all'>{row.key}</p>
                  ),
                },
                {
                  id: 'epoch',
                  header: t('State epoch'),
                  cell: (row) => formatNumber(row.epoch),
                },
                {
                  id: 'archived',
                  header: t('Archived at'),
                  cell: (row) => formatTimestamp(row.archived_at),
                },
              ]}
            />
          )}
        </>
      )}
    </section>
  )
}
