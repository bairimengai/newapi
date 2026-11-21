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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { v4 as uuidv4 } from 'uuid'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  formatNumber,
  formatTimestamp,
  formatTimestampToDate,
} from '@/lib/format'

import {
  getNotification,
  getNotificationCases,
  getNotifications,
  getNotificationStatus,
  resendNotification,
  type Notification,
  type NotificationCase,
  type NotificationDelivery,
} from '../notifications-api'
import { EventEvidence } from './event-evidence'
import { IncidentPanel } from './history-panel'

export function NotificationEventsPanel() {
  const { t } = useTranslation()
  const [tab, setTab] = useState('notifications')
  const [caseID, setCaseID] = useState('')
  return (
    <Tabs value={tab} onValueChange={(value) => setTab(String(value))}>
      <TabsList className='h-auto flex-wrap'>
        <TabsTrigger value='notifications'>
          {t('Notifications and deliveries')}
        </TabsTrigger>
        <TabsTrigger value='cases'>{t('Incident cases')}</TabsTrigger>
        <TabsTrigger value='evidence'>
          {t('Original event evidence')}
        </TabsTrigger>
      </TabsList>
      <TabsContent value='notifications' className='pt-3'>
        <NotificationsPanel caseID={caseID} onCaseChange={setCaseID} />
      </TabsContent>
      <TabsContent value='cases' className='pt-3'>
        <NotificationCasesPanel
          onSelect={(id) => {
            setCaseID(id)
            setTab('notifications')
          }}
        />
      </TabsContent>
      <TabsContent value='evidence' className='pt-3'>
        <IncidentPanel />
      </TabsContent>
    </Tabs>
  )
}

export function NotificationsPanel(props: {
  caseID: string
  onCaseChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('')
  const [selected, setSelected] = useState<number | null>(null)
  const [resending, setResending] = useState<Notification | null>(null)
  const [note, setNote] = useState('')
  const [requestID, setRequestID] = useState('')
  const client = useQueryClient()
  const list = useQuery({
    queryKey: ['line-manager', 'notifications', page, status, props.caseID],
    queryFn: () => getNotifications(page, status, props.caseID),
  })
  const health = useQuery({
    queryKey: ['line-manager', 'notifications', 'status'],
    queryFn: getNotificationStatus,
  })
  const detail = useQuery({
    queryKey: ['line-manager', 'notifications', 'detail', selected],
    queryFn: () => getNotification(selected ?? 0),
    enabled: selected !== null,
  })
  const resend = useMutation({
    mutationFn: resendNotification,
    onSuccess: () => {
      setResending(null)
      void client.invalidateQueries({
        queryKey: ['line-manager', 'notifications'],
      })
    },
  })
  const statusLabel = (value: string) =>
    value === 'smtp_accepted'
      ? t('SMTP accepted (delivery unconfirmed)')
      : t(value)
  let workerLabel = t('Mail worker status unavailable')
  if (health.data?.worker_state === 'running') {
    workerLabel =
      health.data.worker_scope === 'cluster_controller_lease'
        ? t('Mail controller lease active')
        : t('Mail worker running')
  } else if (health.data?.worker_state === 'stopped') {
    workerLabel =
      health.data.worker_scope === 'cluster_controller_lease'
        ? t('No active mail controller lease')
        : t('Mail worker stopped')
  }
  return (
    <div className='space-y-4'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'SMTP acceptance does not confirm delivery or reading. Unknown attempts may have been accepted; manual resend can create duplicate email. Routing is never changed by resend.'
        )}
      </p>
      {health.data && !health.isError && (
        <div className='flex flex-wrap gap-3 rounded-lg border p-3 text-sm'>
          <Badge variant={health.data.enabled ? 'secondary' : 'outline'}>
            {health.data.enabled
              ? t('Email alerts enabled')
              : t('Email alerts disabled')}
          </Badge>
          <Badge
            variant='outline'
            className='h-auto max-w-full whitespace-normal'
          >
            {workerLabel}
          </Badge>
          {health.data.worker_state === 'running' &&
            health.data.worker_lease_expires_at && (
              <span>
                {t('Controller lease expires at')}:{' '}
                {formatTimestampToDate(
                  health.data.worker_lease_expires_at,
                  'milliseconds'
                )}
              </span>
            )}
          <span>
            {t('Pending')}: {formatNumber(health.data.pending)}
          </span>
          <span>
            {t('Sending')}: {formatNumber(health.data.sending)}
          </span>
          <span>
            {t('Failed')}: {formatNumber(health.data.failed)}
          </span>
          <span>
            {t('Oldest pending (seconds)')}:{' '}
            {formatNumber(health.data.oldest_pending_seconds)}
          </span>
          <span>
            {t('Unbatched events')}:{' '}
            {formatNumber(health.data.unbatched_events)}
          </span>
          <span>
            {t('Unknown attempts in last hour')}:{' '}
            {formatNumber(health.data.unknown_last_hour ?? 0)}
          </span>
          {health.data.counter_scope === 'cluster_database' && (
            <p className='text-muted-foreground w-full'>
              {t(
                'Notification counts include all nodes sharing this database.'
              )}
            </p>
          )}
        </div>
      )}
      <div className='flex flex-wrap items-end gap-3'>
        <Field className='max-w-xs'>
          <FieldLabel htmlFor='notification-status'>
            {t('Notification status')}
          </FieldLabel>
          <NativeSelect
            id='notification-status'
            value={status}
            onChange={(event) => {
              setStatus(event.target.value)
              setPage(1)
            }}
          >
            <NativeSelectOption value=''>
              {t('All statuses')}
            </NativeSelectOption>
            {['pending', 'sending', 'smtp_accepted', 'failed', 'cancelled'].map(
              (value) => (
                <NativeSelectOption key={value} value={value}>
                  {statusLabel(value)}
                </NativeSelectOption>
              )
            )}
          </NativeSelect>
        </Field>
        <Field className='max-w-md'>
          <FieldLabel htmlFor='notification-case'>
            {t('Incident case ID')}
          </FieldLabel>
          <Input
            id='notification-case'
            value={props.caseID}
            onChange={(event) => {
              props.onCaseChange(event.target.value)
              setPage(1)
            }}
          />
        </Field>
        <Button
          variant='outline'
          onClick={() => {
            void list.refetch()
            void health.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      {list.isPending && <LoadingState />}
      {(list.isError || health.isError) && (
        <ErrorState
          onRetry={() => {
            void list.refetch()
            void health.refetch()
          }}
        />
      )}
      {list.data && (
        <>
          <StaticDataTable<Notification>
            data={list.data.items ?? []}
            getRowKey={(row) => row.id}
            emptyContent={t('No notifications recorded')}
            tableClassName='min-w-[760px]'
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => formatTimestamp(row.created_at),
              },
              {
                id: 'case',
                header: t('Incident case / group'),
                cell: (row) => (
                  <div className='max-w-56 text-xs break-all'>
                    {row.case_id}
                    <p>{row.group_id}</p>
                  </div>
                ),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => (
                  <div className='max-w-sm text-sm whitespace-pre-wrap'>
                    {statusLabel(row.status)}
                    {row.last_error && (
                      <p className='text-destructive'>{row.last_error}</p>
                    )}
                  </div>
                ),
              },
              {
                id: 'counts',
                header: t('Events / attempts'),
                cell: (row) =>
                  `${formatNumber(row.event_count)} / ${formatNumber(row.tries)}`,
              },
              {
                id: 'action',
                header: t('Actions'),
                cell: (row) => (
                  <div className='flex gap-2'>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setSelected(row.id)}
                    >
                      {t('Delivery details')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={
                        row.status === 'pending' || row.status === 'sending'
                      }
                      onClick={() => {
                        setResending(row)
                        setNote('')
                        setRequestID(uuidv4())
                        resend.reset()
                      }}
                    >
                      {t('Resend notification')}
                    </Button>
                  </div>
                ),
              },
            ]}
          />
          <NotificationPager
            page={page}
            total={list.data.total}
            onChange={setPage}
          />
        </>
      )}
      <Dialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open) setSelected(null)
        }}
        title={t('Delivery details')}
        description={t(
          'Each delivery attempt is retained separately from the original incident events.'
        )}
        contentClassName='sm:max-w-4xl'
      >
        {detail.isPending && <LoadingState />}
        {detail.isError && (
          <ErrorState
            onRetry={() => {
              void detail.refetch()
            }}
          />
        )}
        {detail.data && (
          <div className='space-y-4'>
            <p className='text-sm'>
              {t('Notification ID')}: {detail.data.notification.id} ·{' '}
              {statusLabel(detail.data.notification.status)} · {t('Resend of')}:{' '}
              {detail.data.notification.resend_of || '—'}
            </p>
            <StaticDataTable<NotificationDelivery>
              data={detail.data.deliveries ?? []}
              getRowKey={(row) => row.id}
              emptyContent={t('No delivery attempts yet')}
              columns={[
                {
                  id: 'try',
                  header: t('Attempt'),
                  cell: (row) => formatNumber(row.try_number),
                },
                {
                  id: 'start',
                  header: t('Started at'),
                  cell: (row) => formatTimestamp(row.started_at),
                },
                {
                  id: 'finish',
                  header: t('Finished at'),
                  cell: (row) => formatTimestamp(row.finished_at),
                },
                {
                  id: 'status',
                  header: t('Status / error'),
                  cell: (row) => (
                    <div className='max-w-sm whitespace-pre-wrap'>
                      {statusLabel(row.status)}
                      <p>{row.error}</p>
                    </div>
                  ),
                },
              ]}
            />
            <h3 className='font-medium'>{t('Associated event evidence')}</h3>
            <ul className='space-y-2'>
              {(detail.data.events ?? []).map((event) => (
                <li key={event.id} className='rounded-md border p-3 text-sm'>
                  <p>
                    {formatTimestamp(event.created_at)} · {t(event.kind)}
                  </p>
                  <div className='mt-1 break-all whitespace-pre-wrap'>
                    <EventEvidence detail={event.detail} />
                  </div>
                  {event.request_id && (
                    <p className='mt-1 font-mono text-xs'>{event.request_id}</p>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )}
      </Dialog>
      <Dialog
        open={resending !== null}
        onOpenChange={(open) => {
          if (!open && !resend.isPending) setResending(null)
        }}
        title={t('Confirm notification resend')}
        description={t(
          'A new queued notification will be created. The original delivery attempts and channel state remain unchanged.'
        )}
        footer={
          <Button
            disabled={!note.trim() || resend.isPending}
            onClick={() => {
              if (resending) {
                resend.mutate({
                  id: resending.id,
                  request_id: requestID,
                  note: note.trim(),
                })
              }
            }}
          >
            {t('Queue resend')}
          </Button>
        }
      >
        <Field>
          <FieldLabel htmlFor='notification-resend-note'>
            {t('Resend reason')}
          </FieldLabel>
          <Input
            id='notification-resend-note'
            maxLength={500}
            value={note}
            onChange={(event) => setNote(event.target.value)}
          />
        </Field>
        {resend.isError && (
          <p role='alert' className='text-destructive mt-3 text-sm'>
            {t(
              'Resend failed. Retrying this operation uses the same request ID to avoid duplicate queued notifications.'
            )}
          </p>
        )}
      </Dialog>
    </div>
  )
}

function NotificationCasesPanel(props: { onSelect: (id: string) => void }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['line-manager', 'notification-cases', page],
    queryFn: () => getNotificationCases(page),
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        onRetry={() => {
          void query.refetch()
        }}
      />
    )
  }
  return (
    <div className='space-y-3'>
      <StaticDataTable<NotificationCase>
        data={query.data.items ?? []}
        getRowKey={(row) => row.id}
        emptyContent={t('No incident cases recorded')}
        tableClassName='min-w-[650px]'
        columns={[
          {
            id: 'entity',
            header: t('Target / incident case'),
            cell: (row) => (
              <div className='max-w-sm text-xs break-all'>
                {row.entity_key}
                <p className='text-muted-foreground mt-1'>{row.id}</p>
              </div>
            ),
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (row) => (
              <span>
                {t(row.status)}
                {row.details_expired && (
                  <span>
                    {' '}
                    · {t('Incident details expired; resend unavailable')}
                  </span>
                )}
              </span>
            ),
          },
          {
            id: 'count',
            header: t('Events'),
            cell: (row) => formatNumber(row.event_count),
          },
          {
            id: 'updated',
            header: t('Updated at'),
            cell: (row) => formatTimestamp(row.updated_at),
          },
          {
            id: 'action',
            header: t('Actions'),
            cell: (row) => (
              <Button variant='outline' onClick={() => props.onSelect(row.id)}>
                {t('View case notifications')}
              </Button>
            ),
          },
        ]}
      />
      <NotificationPager
        page={page}
        total={query.data.total}
        onChange={setPage}
      />
    </div>
  )
}

function NotificationPager(props: {
  page: number
  total: number
  onChange: (page: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='flex items-center justify-end gap-3'>
      <Button
        variant='outline'
        disabled={props.page <= 1}
        onClick={() => props.onChange(props.page - 1)}
      >
        {t('Previous')}
      </Button>
      <span>{formatNumber(props.page)}</span>
      <Button
        variant='outline'
        disabled={props.page * 20 >= props.total}
        onClick={() => props.onChange(props.page + 1)}
      >
        {t('Next')}
      </Button>
    </div>
  )
}
