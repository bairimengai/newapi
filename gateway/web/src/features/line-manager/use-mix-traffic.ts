import { useQuery } from '@tanstack/react-query'

import { readManager } from './api'
import type { MixTarget } from './types'

export type MixTraffic = {
  groups: { id: string; inflight: number; queued: number }[]
  models: (MixTarget & { inflight: number; effective_limit: number })[]
}
export function useMixTraffic(lineID: string, alias: string, active: boolean) {
  const traffic = useQuery({
    queryKey: ['line-manager', 'mix-traffic', lineID, alias],
    enabled: active,
    queryFn: () =>
      readManager<MixTraffic>('/mix-traffic', {
        line_id: lineID,
        alias,
      }),
    refetchInterval: 5000,
  })
  return traffic.isError ? undefined : traffic.data
}
