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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { FormNavigationGuard } from '@/features/system-settings/components/form-navigation-guard'

import { getChannels, getConfig, getStatus } from './api'
import { ClusterProtocolPanel } from './components/cluster-protocol-panel'
import { ConfigEditor } from './components/config-editor'
import { HealthPanel } from './components/health-panel'
import { HistoryPanel } from './components/history-panel'
import { NotificationEventsPanel } from './components/notifications-panel'
import { OperationsPanel } from './components/operations-panel'
import { TracePanel } from './components/trace-panel'
import type { ConfigRevision } from './types'

export function LineManager() {
  const { t } = useTranslation()
  const [deskLine, setDeskLine] = useState('')
  const [draftBase, setDraftBase] = useState<ConfigRevision | null>(null)
  const [advanced, setAdvanced] = useState(false)
  const [tab, setTab] = useState('config')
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
  const status = useQuery({
    queryKey: ['line-manager', 'status'],
    queryFn: getStatus,
  })
  const saved = (snapshot: ConfigRevision) => {
    client.setQueryData(['line-manager', 'config'], snapshot)
    void client.invalidateQueries({ queryKey: ['line-manager', 'versions'] })
    void client.invalidateQueries({ queryKey: ['line-manager', 'status'] })
    void client.invalidateQueries({ queryKey: ['line-manager', 'incidents'] })
  }
  let workerStatus = t('Recovery worker stopped')
  if (status.data?.single_instance === false) {
    workerStatus = t('Background jobs run on control nodes')
  } else if (status.data?.worker_running) {
    workerStatus = t('Recovery worker running')
  }
  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>
        {t(advanced ? 'Line Manager' : 'Quick management')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <FormNavigationGuard when={!!draftBase} />
        <Button render={<Link to='/model-operations' />}>
          {t('Model operations')}
        </Button>
        <Button
          variant='outline'
          onClick={() => {
            setAdvanced(!advanced)
            setTab('config')
          }}
        >
          {advanced ? t('Quick management') : t('Advanced')}
        </Button>
        {advanced && (
          <>
            <Button render={<Link to='/line-monitor' />}>
              {t('Channel monitor')}
            </Button>
            <Button variant='outline' render={<Link to='/channels' />}>
              {t('Native channels')}
            </Button>
            <Button
              variant='outline'
              render={
                <Link
                  to='/usage-logs/$section'
                  params={{ section: 'common' }}
                />
              }
            >
              {t('Native usage logs')}
            </Button>
          </>
        )}
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-4 pb-6'>
          {advanced && (
            <div className='flex flex-wrap items-center gap-2 rounded-lg border p-3 text-sm'>
              {status.data && (
                <>
                  <Badge variant='outline'>
                    {status.data.single_instance
                      ? t('Single-instance deployment')
                      : t('Cluster deployment')}
                  </Badge>
                  <Badge
                    variant={status.data.ready ? 'secondary' : 'destructive'}
                  >
                    {status.data.ready
                      ? t('Routing ready')
                      : t('Routing unavailable')}
                  </Badge>
                  <span className='text-muted-foreground'>{workerStatus}</span>
                </>
              )}
              {status.isError && (
                <span className='text-destructive'>
                  {t('Runtime status unavailable')}
                </span>
              )}
              <span className='text-muted-foreground'>
                {t(
                  'Native authentication, token accounting and model pricing are preserved.'
                )}
              </span>
            </div>
          )}
          {(config.isPending || channels.isPending) && <LoadingState />}
          {(config.isError || channels.isError) && (
            <ErrorState
              description={t(
                'Unable to load line configuration or native channels.'
              )}
              onRetry={() => {
                void config.refetch()
                void channels.refetch()
              }}
            />
          )}
          {config.data && channels.data && (
            <Tabs value={tab} onValueChange={setTab}>
              {advanced && (
                <TabsList className='h-auto max-w-full flex-wrap justify-start'>
                  <TabsTrigger value='config'>{t('Configuration')}</TabsTrigger>
                  <TabsTrigger value='health'>{t('Health states')}</TabsTrigger>
                  <TabsTrigger value='traces'>
                    {t('Request traces')}
                  </TabsTrigger>
                  <TabsTrigger value='events'>{t('Events')}</TabsTrigger>
                  <TabsTrigger value='operations'>
                    {t('Operations')}
                  </TabsTrigger>
                  <TabsTrigger value='versions'>
                    {t('Version history')}
                  </TabsTrigger>
                </TabsList>
              )}
              <TabsContent
                value='config'
                className='space-y-4 pt-3'
                keepMounted
              >
                {advanced && status.data?.single_instance === false && (
                  <ClusterProtocolPanel showProtocols={false} />
                )}
                <ConfigEditor
                  compact={!advanced}
                  deskLine={deskLine}
                  onDeskLineChange={setDeskLine}
                  key={draftBase?.revision ?? config.data.revision}
                  snapshot={draftBase ?? config.data}
                  onDraftBase={setDraftBase}
                  channels={channels.data}
                  onSaved={(s) => {
                    setDraftBase(null)
                    saved(s)
                  }}
                />
              </TabsContent>
              <TabsContent value='health' className='pt-3'>
                <HealthPanel
                  minSamples={config.data.config.health.min_samples}
                />
              </TabsContent>
              <TabsContent value='traces' className='pt-3'>
                <TracePanel />
              </TabsContent>
              <TabsContent value='events' className='pt-3'>
                <NotificationEventsPanel />
              </TabsContent>
              <TabsContent value='operations' className='pt-3'>
                <OperationsPanel config={config.data.config} />
              </TabsContent>
              <TabsContent value='versions' className='pt-3'>
                <HistoryPanel snapshot={config.data} onSaved={saved} />
              </TabsContent>
            </Tabs>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
