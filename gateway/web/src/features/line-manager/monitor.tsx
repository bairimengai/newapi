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
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ChannelsProvider } from '@/features/channels/components/channels-provider'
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
import { NotificationEventsPanel } from './components/notifications-panel'
import { OperationsPanel } from './components/operations-panel'
import { TracePanel } from './components/trace-panel'
import type { ConfigRevision } from './types'

const ChannelDrawer = lazy(async () => ({
  default: (
    await import('@/features/channels/components/drawers/channel-mutate-drawer')
  ).ChannelMutateDrawer,
}))

export function LineMonitor() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const user = useAuthStore((s) => s.auth.user)
  const [openedEditor, setOpenedEditor] = useState(false)
  const [create, setCreate] = useState(false)
  const config = useQuery({
    queryKey: ['line-manager', 'config'],
    queryFn: getConfig,
  })
  const channels = useQuery({
    queryKey: ['line-manager', 'channels'],
    queryFn: getChannels,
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
      <SectionPageLayout.Title>{t('Channel monitor')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          render={
            <Link to='/usage-logs/$section' params={{ section: 'common' }} />
          }
        >
          {t('Native usage logs')}
        </Button>
        <Button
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
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <Tabs
          defaultValue='exceptions'
          onValueChange={(value) => {
            if (value === 'edit') setOpenedEditor(true)
          }}
          className='min-w-0 space-y-3 pb-6'
        >
          <TabsList className='h-auto max-w-full flex-wrap justify-start'>
            <TabsTrigger value='exceptions'>
              {t('Abnormal requests')}
            </TabsTrigger>
            <TabsTrigger value='health'>
              {t('Affected channels and models')}
            </TabsTrigger>
            <TabsTrigger value='traces'>{t('Rotation log')}</TabsTrigger>
            <TabsTrigger value='edit'>{t('Replace channel')}</TabsTrigger>
            <TabsTrigger value='events'>{t('Events')}</TabsTrigger>
            <TabsTrigger value='operations'>{t('Operations')}</TabsTrigger>
            <TabsTrigger value='versions'>{t('Version history')}</TabsTrigger>
          </TabsList>
          <TabsContent value='exceptions'>
            <TracePanel anomalies live />
          </TabsContent>
          <TabsContent value='health' className='space-y-4'>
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
          </TabsContent>
          <TabsContent value='traces'>
            <TracePanel live />
          </TabsContent>
          <TabsContent value='edit' keepMounted>
            {config.isPending || channels.isPending ? <LoadingState /> : null}
            {config.isError || channels.isError ? (
              <ErrorState onRetry={retry} />
            ) : null}
            {openedEditor && config.data && channels.data && (
              <ConfigEditor
                quickReplace
                key={config.data.revision}
                snapshot={config.data}
                channels={channels.data}
                onSaved={saved}
              />
            )}
          </TabsContent>
          <TabsContent value='events'>
            <NotificationEventsPanel />
          </TabsContent>
          <TabsContent value='operations'>
            {config.data ? (
              <OperationsPanel config={config.data.config} />
            ) : (
              configPlaceholder
            )}
          </TabsContent>
          <TabsContent value='versions'>
            {config.data ? (
              <HistoryPanel snapshot={config.data} onSaved={saved} />
            ) : (
              configPlaceholder
            )}
          </TabsContent>
        </Tabs>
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
