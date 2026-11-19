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
import { formatTimestamp } from '@/lib/format'

import { readManager } from '../api'

type NativeTask = {
  attempt: number
  task_id: string
  available: boolean
  status?: string
  progress?: string
  submit_time?: number
  start_time?: number
  finish_time?: number
  terminal?: boolean
}
const taskStatuses: Record<string, string> = {
  NOT_START: 'Not started',
  SUBMITTED: 'Submitted',
  QUEUED: 'Queued',
  IN_PROGRESS: 'In progress',
  SUCCESS: 'Generation completed',
  FAILURE: 'Generation failed',
  UNKNOWN: 'Unknown',
}
export function NativeTaskResults(props: { id: string }) {
  const { t } = useTranslation()
  const [opened, setOpened] = useState(false)
  const query = useQuery({
    queryKey: ['line-manager', 'native-tasks', props.id],
    queryFn: () =>
      readManager<{ items: NativeTask[] }>(
        `/logs/${encodeURIComponent(props.id)}/tasks`
      ),
    enabled: opened,
  })
  return (
    <section className='space-y-3 rounded-lg border p-3 text-sm'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 className='font-medium'>{t('Native task results')}</h3>
        <Button
          type='button'
          variant='outline'
          disabled={query.isFetching}
          onClick={() => {
            if (opened) {
              void query.refetch()
            } else {
              setOpened(true)
            }
          }}
        >
          {opened ? t('Refresh task results') : t('Query native task results')}
        </Button>
      </div>
      <p className='text-muted-foreground'>
        {t(
          'Task acceptance is not generation completion. Final status below comes from native task records; querying does not submit another task.'
        )}
      </p>
      {opened && query.isPending && <LoadingState />}
      {opened && query.isError && (
        <ErrorState
          onRetry={() => {
            void query.refetch()
          }}
        />
      )}
      {opened && query.data && (
        <StaticDataTable
          data={query.data.items ?? []}
          getRowKey={(row) => `${row.attempt}:${row.task_id}`}
          emptyContent={t(
            'No linked native task records. Completion is unknown.'
          )}
          columns={[
            {
              id: 'attempt',
              header: t('Attempt'),
              cell: (row) => `#${row.attempt}`,
            },
            {
              id: 'id',
              header: t('Native task ID'),
              cell: (row) => <span className='break-all'>{row.task_id}</span>,
            },
            {
              id: 'status',
              header: t('Generation result'),
              cell: (row) =>
                row.available
                  ? t(taskStatuses[row.status ?? ''] ?? 'Unknown')
                  : t('Task record unavailable; completion is unknown'),
            },
            {
              id: 'progress',
              header: t('Progress'),
              cell: (row) =>
                row.available ? row.progress || t('Unknown') : '—',
            },
            {
              id: 'finished',
              header: t('Finished at'),
              cell: (row) =>
                row.available && row.terminal && row.finish_time
                  ? formatTimestamp(row.finish_time)
                  : t('Not recorded'),
            },
          ]}
        />
      )}
    </section>
  )
}
