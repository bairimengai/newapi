import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'

import { getConfig, getChannels } from './api'
import { ModelOperations } from './components/model-operations'
import type { OperationsSearch } from './operations-search'

export function OperationsPage({
  detail,
  search,
}: {
  detail: boolean
  search: OperationsSearch
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const client = useQueryClient()
  const config = useQuery({
    queryKey: ['line-manager', 'config'],
    queryFn: getConfig,
    refetchOnWindowFocus: false,
  })
  const channels = useQuery({
    queryKey: ['line-manager', 'channels'],
    queryFn: getChannels,
  })
  const filters = { q: search.q, abnormal: search.abnormal, page: search.page }
  const selected = detail
    ? { line: search.line ?? '', alias: search.alias ?? '' }
    : undefined
  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>
        {t(detail ? 'Candidate details' : 'Model operations')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        {detail && (
          <Button
            variant='outline'
            render={<Link to='/model-operations' search={filters} />}
          >
            {t('Back to model list')}
          </Button>
        )}
        <Button variant='outline' render={<Link to='/line-manager' />}>
          {t('Quick management')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {(config.isPending || channels.isPending) && <LoadingState />}
        {(config.isError || channels.isError) && (
          <ErrorState
            onRetry={() => {
              void config.refetch()
              void channels.refetch()
            }}
          />
        )}
        {config.data && channels.data && (
          <ModelOperations
            key={JSON.stringify(selected) ?? 'list'}
            snapshot={config.data}
            channels={channels.data}
            selected={selected}
            query={search.q ?? ''}
            anomalies={!!search.abnormal}
            page={search.page ?? 1}
            onPage={(page) => {
              void navigate({
                to: '/model-operations',
                search: { ...filters, page },
                replace: true,
              })
            }}
            onFilters={(q, abnormal) => {
              void navigate({
                to: detail ? '/model-operations/detail' : '/model-operations',
                search: {
                  ...search,
                  page: undefined,
                  q: q || undefined,
                  abnormal: abnormal || undefined,
                },
                replace: true,
                resetScroll: false,
              })
            }}
            onSaved={(s) => {
              client.setQueryData(['line-manager', 'config'], s)
              void client.invalidateQueries({
                queryKey: ['line-manager', 'versions'],
              })
              void client.invalidateQueries({
                queryKey: ['line-manager', 'status'],
              })
            }}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
