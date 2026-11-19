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
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { readManager } from '../api'

type ClusterStatus = {
  mode: 'standalone' | 'cluster'
  role: string
  node: string
  globally_coordinated: boolean
  failure_mode: 'reject'
  revision?: number
  publication_state: 'pending' | 'acknowledged'
  active_gateways: number
  acknowledged_gateways: number
  nodes: {
    name: string
    role: string
    revision: number
    heartbeat: number
    last_error: string
  }[]
}
type ProtocolCapability = {
  kind: string
  retry_boundary: string
  completion: string
  first_text: boolean
  token_threshold: boolean
}

export function ClusterProtocolPanel(props: { showProtocols?: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cluster = useQuery({
    queryKey: ['line-manager', 'cluster'],
    queryFn: () => readManager<ClusterStatus>('/cluster'),
    refetchInterval: (query) =>
      query.state.data?.publication_state === 'pending' ? 5000 : 30000,
  })
  const protocols = useQuery({
    queryKey: ['line-manager', 'protocols'],
    queryFn: () => readManager<ProtocolCapability[]>('/protocols'),
    enabled: props.showProtocols !== false,
    staleTime: 60_000,
  })
  const kinds: Record<string, string> = {
    text: t('Text'),
    image: t('Image'),
    audio: t('Audio'),
    task: t('Asynchronous task'),
    realtime: t('Realtime session'),
  }
  const retries: Record<string, string> = {
    before_downstream_response: t('Before sending a response to the client'),
    explicit_upstream_rejection_only: t(
      'Only after an explicit upstream rejection'
    ),
    before_acceptance_explicit_rejection_only: t(
      'Explicit rejection before task acceptance only'
    ),
    rejected_handshake_before_upstream_session: t(
      'Rejected handshake before a session is established only'
    ),
  }
  const completions: Record<string, string> = {
    response_completed: t('Response completed'),
    image_payload_completed: t('Image payload completed'),
    audio_or_transcription_completed: t('Audio or transcription completed'),
    'submission_accepted; final_result_uses_native_task_query': t(
      'Submission accepted; query final results through native tasks'
    ),
    session_closed: t('Session closed'),
  }
  return (
    <section className='space-y-4 rounded-lg border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h3 className='font-medium'>
          {t('Gateway loading and protocol support')}
        </h3>
        <Button
          type='button'
          variant='outline'
          disabled={cluster.isFetching}
          onClick={() => {
            void cluster.refetch()
            if (props.showProtocols !== false) void protocols.refetch()
          }}
        >
          {t('Refresh gateway status')}
        </Button>
      </div>
      {cluster.isPending && <LoadingState />}
      {cluster.isError && (
        <ErrorState
          onRetry={() => {
            void cluster.refetch()
          }}
        />
      )}
      {cluster.data && (
        <>
          <p className='text-sm'>
            {t('Saved configuration revision')}:{' '}
            {cluster.data.revision == null
              ? t('Unknown')
              : formatNumber(cluster.data.revision, locale)}
          </p>
          {cluster.data.mode === 'standalone' ? (
            <p role='status'>
              {t(
                'Single gateway mode. No cross-node coordination is required; global multi-node ordering is not claimed.'
              )}
            </p>
          ) : (
            <>
              <p role='status'>
                {cluster.data.publication_state === 'acknowledged'
                  ? t('All online gateways have loaded the saved revision.')
                  : t(
                      'Configuration is saved. Waiting for online gateways to load it.'
                    )}
              </p>
              <p className='text-sm'>
                {t('Gateways loaded')}:{' '}
                {formatNumber(cluster.data.acknowledged_gateways, locale)} /{' '}
                {formatNumber(cluster.data.active_gateways, locale)}
              </p>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'When shared coordination is unavailable, enhanced requests are rejected instead of silently switching to local routing.'
                )}
              </p>
              <StaticDataTable
                data={cluster.data.nodes ?? []}
                getRowKey={(row) => row.name}
                emptyContent={t('No online gateway nodes')}
                columns={[
                  {
                    id: 'node',
                    header: t('Gateway node'),
                    cell: (row) => (
                      <span className='break-all'>{row.name}</span>
                    ),
                  },
                  { id: 'role', header: t('Role'), cell: (row) => row.role },
                  {
                    id: 'revision',
                    header: t('Loaded revision'),
                    cell: (row) => formatNumber(row.revision, locale),
                  },
                  {
                    id: 'heartbeat',
                    header: t('Last heartbeat'),
                    cell: (row) =>
                      row.heartbeat
                        ? formatTimestamp(Math.floor(row.heartbeat / 1000))
                        : t('Unknown'),
                  },
                  {
                    id: 'error',
                    header: t('Error'),
                    cell: (row) => (
                      <span className='break-words'>
                        {row.last_error || '—'}
                      </span>
                    ),
                  },
                ]}
              />
            </>
          )}
        </>
      )}
      {props.showProtocols !== false && (
        <>
          {protocols.isPending && <LoadingState />}
          {protocols.isError && (
            <ErrorState
              onRetry={() => {
                void protocols.refetch()
              }}
            />
          )}
          {protocols.data && (
            <StaticDataTable
              data={protocols.data}
              getRowKey={(row) => row.kind}
              columns={[
                {
                  id: 'kind',
                  header: t('Protocol'),
                  cell: (row) => kinds[row.kind] ?? t('Unknown'),
                },
                {
                  id: 'retry',
                  header: t('Safe retry boundary'),
                  cell: (row) => retries[row.retry_boundary] ?? t('Unknown'),
                },
                {
                  id: 'completion',
                  header: t('Completion meaning'),
                  cell: (row) => completions[row.completion] ?? t('Unknown'),
                },
                {
                  id: 'first',
                  header: t('First text time'),
                  cell: (row) =>
                    t(row.first_text ? 'Supported' : 'Not applicable'),
                },
                {
                  id: 'tokens',
                  header: t('Output token thresholds'),
                  cell: (row) =>
                    t(row.token_threshold ? 'Supported' : 'Not applicable'),
                },
              ]}
            />
          )}
          <p className='text-muted-foreground text-sm'>
            {t(
              'Accepted tasks remain on their original channel. Established sessions are never spliced or replayed. Protocol support does not prove that a configured supplier supports that model.'
            )}
          </p>
        </>
      )}
    </section>
  )
}
