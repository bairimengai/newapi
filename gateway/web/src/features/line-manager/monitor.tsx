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
import { getRouteApi, Link } from '@tanstack/react-router'
import { ArrowLeft, ChevronDown } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ChannelsProvider } from '@/features/channels/components/channels-provider'
import { ApiInfoPanel } from '@/features/dashboard/components/overview/api-info-panel'
import { UptimePanel } from '@/features/dashboard/components/overview/uptime-panel'
import { useDashboardContentVisibility } from '@/features/dashboard/hooks/use-status-data'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

import { getConfig, getChannels } from './api'
import { ConfigEditor } from './components/config-editor'
import { HealthPanel } from './components/health-panel'
import { HistoryPanel } from './components/history-panel'
import { MonitorOverview } from './components/monitor-overview'
import { NotificationEventsPanel } from './components/notifications-panel'
import { OperationsPanel } from './components/operations-panel'
import { TracePanel } from './components/trace-panel'
import type { ConfigRevision } from './types'

const ChannelDrawer = lazy(async () => ({
  default: (
    await import('@/features/channels/components/drawers/channel-mutate-drawer')
  ).ChannelMutateDrawer,
}))

const views = {
  'api-info': 'API Info',
  uptime: 'Uptime',
  health: 'Affected channels and models',
  exceptions: 'Abnormal requests',
  traces: 'Rotation log',
  edit: 'Replace channel',
  events: 'Events',
  operations: 'Operations',
  queue: 'Queue settings',
  versions: 'Version history',
} as const

type MonitorView = 'overview' | keyof typeof views
const monitorRoute = getRouteApi('/_authenticated/line-monitor/')

export function LineMonitor() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const user = useAuthStore((s) => s.auth.user)
  const [openedEditor, setOpenedEditor] = useState(false)
  const { tab } = monitorRoute.useSearch()
  const changeRoute = monitorRoute.useNavigate()
  const visibility = useDashboardContentVisibility()
  const hiddenTab =
    (tab === 'api-info' && !visibility.apiInfo) ||
    (tab === 'uptime' && !visibility.uptimeKuma)
  const view = hiddenTab ? 'overview' : (tab ?? 'overview')
  const mainView =
    view === 'overview' || view === 'api-info' || view === 'uptime'
  const navigate = (next: MonitorView) => {
    if (next === 'edit') setOpenedEditor(true)
    void changeRoute({
      search: { tab: next === 'overview' ? undefined : next },
      resetScroll: false,
    })
  }
  const [create, setCreate] = useState(false)
  const config = useQuery({
    queryKey: ['line-manager', 'config'],
    queryFn: getConfig,
  })
  const channels = useQuery({
    queryKey: ['line-manager', 'channels'],
    queryFn: getChannels,
    refetchInterval: view === 'overview' ? 30000 : false,
  })
  const saved = (snapshot: ConfigRevision) => {
    client.setQueryData(['line-manager', 'config'], snapshot)
    void client.invalidateQueries({ queryKey: ['line-manager', 'versions'] })
    void client.invalidateQueries({ queryKey: ['line-manager', 'incidents'] })
    void client.invalidateQueries({ queryKey: ['line-manager', 'status'] })
  }
  const retry = () => {
    void config.refetch()
    void channels.refetch()
  }
  const configPlaceholder = config.isError ? (
    <ErrorState onRetry={retry} />
  ) : (
    <LoadingState />
  )
  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>
        {mainView ? t('Channel monitor') : t(views[view])}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        {!mainView && (
          <Button variant='outline' onClick={() => navigate('overview')}>
            <ArrowLeft />
            {t('Back to overview')}
          </Button>
        )}
        {view !== 'edit' && (
          <Button onClick={() => navigate('edit')}>
            {t('Replace channel')}
          </Button>
        )}
        <Button
          variant='outline'
          disabled={
            !hasPermission(
              user,
              ADMIN_PERMISSION_RESOURCES.CHANNEL,
              ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
            )
          }
          onClick={() => setCreate(true)}
        >
          {t('Create Channel')}
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant='ghost' />}>
            {t('More records')}
            <ChevronDown />
          </DropdownMenuTrigger>
          <DropdownMenuContent align='end'>
            {(
              [
                'exceptions',
                'health',
                'traces',
                'events',
                'operations',
                'versions',
              ] as const
            ).map((key) => (
              <DropdownMenuItem key={key} onClick={() => navigate(key)}>
                {t(views[key])}
              </DropdownMenuItem>
            ))}
            <DropdownMenuItem render={<Link to='/line-manager' />}>
              {t('Line Manager')}
            </DropdownMenuItem>
            <DropdownMenuItem
              render={
                <Link
                  to='/usage-logs/$section'
                  params={{ section: 'common' }}
                />
              }
            >
              {t('Native usage logs')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='min-w-0 space-y-4 pb-6'>
          {mainView && (
            <Tabs value={view} onValueChange={(next) => navigate(next)}>
              {(visibility.apiInfo || visibility.uptimeKuma) && (
                <TabsList aria-label={t('Channel monitor')}>
                  <TabsTrigger value='overview'>{t('Overview')}</TabsTrigger>
                  {visibility.apiInfo && (
                    <TabsTrigger value='api-info'>{t('API Info')}</TabsTrigger>
                  )}
                  {visibility.uptimeKuma && (
                    <TabsTrigger value='uptime'>{t('Uptime')}</TabsTrigger>
                  )}
                </TabsList>
              )}
              <TabsContent value='overview'>
                <MonitorOverview
                  channels={channels}
                  onHealth={() => navigate('health')}
                  onRotation={() => navigate('traces')}
                  onExceptions={() => navigate('exceptions')}
                  onQueueSettings={() => navigate('queue')}
                />
              </TabsContent>
              {visibility.apiInfo && (
                <TabsContent value='api-info'>
                  <ApiInfoPanel />
                </TabsContent>
              )}
              {visibility.uptimeKuma && (
                <TabsContent value='uptime'>
                  <UptimePanel />
                </TabsContent>
              )}
            </Tabs>
          )}
          {view === 'exceptions' && <TracePanel anomalies live />}
          {view === 'health' && (
            <div className='space-y-4'>
              {channels.isError && <ErrorState onRetry={retry} />}
              {channels.data?.some((channel) => channel.status !== 1) && (
                <section className='space-y-2 rounded-lg border p-4'>
                  <h3 className='font-medium'>
                    {t('Native channel unavailable')}
                  </h3>
                  <ul className='flex flex-wrap gap-3 text-sm'>
                    {channels.data
                      .filter((channel) => channel.status !== 1)
                      .map((channel) => (
                        <li key={channel.id}>
                          #{channel.id} {channel.name}
                        </li>
                      ))}
                  </ul>
                </section>
              )}
              <HealthPanel
                anomalies
                minSamples={config.data?.config.health.min_samples}
              />
            </div>
          )}
          {view === 'traces' && <TracePanel live />}
          {(openedEditor || view === 'edit') && (
            <div hidden={view !== 'edit'}>
              {config.isPending || channels.isPending ? <LoadingState /> : null}
              {config.isError || channels.isError ? (
                <ErrorState onRetry={retry} />
              ) : null}
              {config.data && channels.data && (
                <ConfigEditor
                  quickReplace
                  key={config.data.revision}
                  snapshot={config.data}
                  channels={channels.data}
                  onSaved={saved}
                />
              )}
            </div>
          )}
          {view === 'events' && <NotificationEventsPanel />}
          {view === 'queue' &&
            (config.data ? (
              <ConfigEditor
                executionOnly
                key={config.data.revision}
                snapshot={config.data}
                channels={channels.data ?? []}
                onSaved={saved}
              />
            ) : (
              configPlaceholder
            ))}
          {view === 'operations' &&
            (config.data ? (
              <OperationsPanel config={config.data.config} />
            ) : (
              configPlaceholder
            ))}
          {view === 'versions' &&
            (config.data ? (
              <HistoryPanel snapshot={config.data} onSaved={saved} />
            ) : (
              configPlaceholder
            ))}
        </div>
        {create && (
          <ChannelsProvider>
            <Suspense fallback={<LoadingState />}>
              <ChannelDrawer
                open
                currentRow={null}
                onOpenChange={(open) => {
                  setCreate(open)
                  if (!open) {
                    void client.invalidateQueries({
                      queryKey: ['line-manager', 'channels'],
                    })
                  }
                }}
              />
            </Suspense>
          </ChannelsProvider>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
