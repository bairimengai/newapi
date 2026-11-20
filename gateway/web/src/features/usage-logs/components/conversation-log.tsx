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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { LogsFilterInput } from './logs-filter-toolbar'

type Body = { text: string; partial: boolean }
type Result = {
  enabled: boolean
  attempts: {
    id: string
    channel: number
    model: string
    status: number
    request: Body
    response: Body
  }[]
}

function ConversationLookup() {
  const { t } = useTranslation()
  const [draft, setDraft] = useState('')
  const [id, setId] = useState('')
  const client = useQueryClient()
  const [confirm, setConfirm] = useState(false)
  const clear = useMutation({
    mutationFn: async (requestId: string) => {
      const result = await api.delete('/api/log/conversation', {
        params: { request_id: requestId },
      })
      requireServerSuccess(result.data)
    },
    onSuccess: (_, requestId) => {
      client.setQueryData<Result>(
        ['conversation-log', requestId],
        (previous) => previous && { ...previous, attempts: [] }
      )
      setConfirm(false)
    },
  })
  const query = useQuery({
    queryKey: ['conversation-log', id],
    queryFn: async ({ signal }) => {
      const response = await api.get<{ success: boolean; data: Result }>(
        '/api/log/conversation',
        {
          params: { request_id: id },
          signal,
          disableDuplicate: true,
        }
      )
      return requireServerSuccess(response.data).data
    },
    enabled: Boolean(id),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  })
  return (
    <div className='space-y-4'>
      <form
        className='flex gap-2'
        onSubmit={(event) => {
          event.preventDefault()
          if (!draft.trim()) return
          if (id === draft.trim()) void query.refetch()
          else setId(draft.trim())
        }}
      >
        <LogsFilterInput
          aria-label={t('Request ID')}
          placeholder={t('Request ID')}
          maxLength={128}
          value={draft}
          onChange={(event) => {
            setDraft(event.target.value)
            setId('')
          }}
        />
        <Button
          size='sm'
          type='submit'
          disabled={!draft.trim() || query.isFetching}
        >
          {t('Search')}
        </Button>
      </form>
      {id && Boolean(query.data?.attempts.length) && (
        <>
          <Button
            variant='destructive'
            size='sm'
            onClick={() => setConfirm(true)}
          >
            {t('Delete conversation log')}
          </Button>
          <ConfirmDialog
            open={confirm}
            onOpenChange={setConfirm}
            title={t('Delete conversation log')}
            desc={id}
            destructive
            confirmText={t('Delete')}
            isLoading={clear.isPending}
            handleConfirm={() => clear.mutate(id)}
          />
        </>
      )}
      {id && query.isFetching && <LoadingState />}
      {id && query.isError && (
        <ErrorState onRetry={() => void query.refetch()} />
      )}
      {id &&
        query.data &&
        !query.isFetching &&
        (query.data.attempts.length === 0 ? (
          <p role='status'>
            {query.data.enabled
              ? t('No retained conversation for this request')
              : t('Conversation capture is disabled')}
          </p>
        ) : (
          query.data.attempts.map((row) => (
            <section key={row.id} className='space-y-2 border-t pt-3'>
              <h3 className='font-medium'>
                {t('Channel')} {row.channel} · {row.model} ·{' '}
                {row.status ? `HTTP ${row.status}` : t('Request failed')}
              </h3>
              {(
                [
                  ['Request body', row.request],
                  ['Upstream response', row.response],
                ] as const
              ).map(([label, body]) => (
                <div key={label}>
                  <h4 className='text-muted-foreground text-sm'>
                    {t(label)} {body.partial && `(${t('Incomplete')})`}
                  </h4>
                  <pre className='bg-muted max-h-80 overflow-auto rounded p-2 text-xs break-all whitespace-pre-wrap'>
                    {body.text || '—'}
                  </pre>
                </div>
              ))}
            </section>
          ))
        ))}
    </div>
  )
}

export function ConversationLog() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      title={t('Conversation log')}
      trigger={
        <Button variant='outline' size='sm'>
          {t('Conversation log')}
        </Button>
      }
    >
      {open && <ConversationLookup />}
    </Dialog>
  )
}
