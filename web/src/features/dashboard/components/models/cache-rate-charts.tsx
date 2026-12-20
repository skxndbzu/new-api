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
import { VChart } from '@visactor/react-vchart'
import { Database, DatabaseZap, User, Users } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  getChannelQuotaDates,
  getGroupQuotaDates,
  getUserQuotaDataByUsers,
} from '@/features/dashboard/api'
import { DEFAULT_TIME_GRANULARITY } from '@/features/dashboard/constants'
import {
  getDefaultDays,
  processCacheRateChartData,
} from '@/features/dashboard/lib'
import type {
  CacheRateChartRow,
  CacheRateDimension,
  CacheRateMetric,
  DashboardFilters,
  QuotaDataItem,
} from '@/features/dashboard/types'
import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { computeTimeRange } from '@/lib/time'
import { useChartTheme } from '@/lib/use-chart-theme'
import { VCHART_OPTION } from '@/lib/vchart'
import { useAuthStore } from '@/stores/auth-store'

import { PanelWrapper } from '../ui/panel-wrapper'

interface CacheRateChartsProps {
  filters?: DashboardFilters
  data: QuotaDataItem[]
  loading?: boolean
  timeGranularity?: DashboardFilters['time_granularity']
}

const METRIC_OPTIONS: Array<{
  value: CacheRateMetric
  labelKey: string
}> = [
  { value: 'read', labelKey: 'Cache Read Rate' },
  { value: 'creation', labelKey: 'Cache Creation Rate' },
  { value: 'hit', labelKey: 'Cache Hit Rate' },
]

// The channel and user dimensions expose cross-user data, so they stay
// admin-only; regular users get the model and their own group dimensions.
const DIMENSION_OPTIONS: Array<{
  value: CacheRateDimension
  labelKey: string
  icon: typeof Database
}> = [
  { value: 'model', labelKey: 'By model', icon: Database },
  { value: 'channel', labelKey: 'By channel', icon: DatabaseZap },
  { value: 'group', labelKey: 'By group', icon: Users },
  { value: 'user', labelKey: 'By user', icon: User },
]

export function CacheRateCharts(props: CacheRateChartsProps) {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()
  const isAdmin = useAuthStore((state) => {
    const role = state.auth.user?.role
    return role != null && role >= ROLE.ADMIN
  })
  const [dimension, setDimension] = useState<CacheRateDimension>('model')
  const [metric, setMetric] = useState<CacheRateMetric>('read')
  const timeGranularity =
    props.timeGranularity ??
    props.filters?.time_granularity ??
    DEFAULT_TIME_GRANULARITY

  const timeRange = useMemo(
    () =>
      computeTimeRange(
        getDefaultDays(props.filters?.time_granularity),
        props.filters?.start_timestamp,
        props.filters?.end_timestamp
      ),
    [props.filters]
  )

  const filterUsername = props.filters?.username
  const channelQuery = useQuery({
    queryKey: [
      'dashboard-channel-quota-data',
      timeRange.start_timestamp,
      timeRange.end_timestamp,
      filterUsername,
    ],
    queryFn: async () => {
      const response = await getChannelQuotaDates({
        start_timestamp: timeRange.start_timestamp,
        end_timestamp: timeRange.end_timestamp,
        username: filterUsername,
      })
      if (!response.success) {
        throw createServerError(
          response,
          response.message || t('Failed to load cache analytics')
        )
      }
      return response.data ?? []
    },
    enabled: isAdmin && dimension === 'channel',
    staleTime: 60 * 1000,
  })

  // Regular users hit the self endpoint (own rows only), so the username
  // filter is admin-only here.
  const groupQuery = useQuery({
    queryKey: [
      'dashboard-group-quota-data',
      isAdmin,
      timeRange.start_timestamp,
      timeRange.end_timestamp,
      isAdmin ? filterUsername : undefined,
    ],
    queryFn: async () => {
      const response = await getGroupQuotaDates(
        {
          start_timestamp: timeRange.start_timestamp,
          end_timestamp: timeRange.end_timestamp,
          ...(isAdmin && filterUsername ? { username: filterUsername } : {}),
        },
        isAdmin
      )
      if (!response.success) {
        throw createServerError(
          response,
          response.message || t('Failed to load cache analytics')
        )
      }
      return response.data ?? []
    },
    enabled: dimension === 'group',
    staleTime: 60 * 1000,
  })

  const userQuery = useQuery({
    queryKey: [
      'dashboard-user-quota-data',
      timeRange.start_timestamp,
      timeRange.end_timestamp,
      filterUsername,
    ],
    queryFn: async () => {
      const response = await getUserQuotaDataByUsers({
        start_timestamp: timeRange.start_timestamp,
        end_timestamp: timeRange.end_timestamp,
        ...(filterUsername ? { username: filterUsername } : {}),
      })
      if (!response.success) {
        throw createServerError(response, t('Failed to load cache analytics'))
      }
      return response.data ?? []
    },
    enabled: isAdmin && dimension === 'user',
    staleTime: 60 * 1000,
  })

  const rows: CacheRateChartRow[] = useMemo(() => {
    if (dimension === 'channel') {
      // Two channels can share one display name; keep them distinct by
      // suffixing the channel id, but only for channel ids that are not the
      // name's first owner, so a channel's own rows across time buckets
      // always stay in one series.
      const nameFirstChannel = new Map<string, number>()
      return (channelQuery.data ?? []).map((item) => {
        const name = item.channel_name || `channel-${item.channel_id}`
        const firstChannel = nameFirstChannel.get(name)
        if (firstChannel === undefined) {
          nameFirstChannel.set(name, item.channel_id)
        }
        const duplicateOfOtherChannel =
          firstChannel !== undefined && firstChannel !== item.channel_id
        return {
          series: duplicateOfOtherChannel
            ? `${name} (#${item.channel_id})`
            : name,
          created_at: Number(item.created_at) || 0,
          count: Number(item.cache_stats_count) || 0,
          prompt_tokens: Number(item.prompt_tokens) || 0,
          cache_read_tokens: Number(item.cache_read_tokens) || 0,
          cache_creation_tokens: Number(item.cache_creation_tokens) || 0,
          cache_hit_count: Number(item.cache_hit_count) || 0,
        }
      })
    }
    if (dimension === 'group') {
      return (groupQuery.data ?? []).map((item) => ({
        series: item.use_group || 'Unknown',
        created_at: Number(item.created_at) || 0,
        count: Number(item.cache_stats_count) || 0,
        prompt_tokens: Number(item.prompt_tokens) || 0,
        cache_read_tokens: Number(item.cache_read_tokens) || 0,
        cache_creation_tokens: Number(item.cache_creation_tokens) || 0,
        cache_hit_count: Number(item.cache_hit_count) || 0,
      }))
    }
    if (dimension === 'user') {
      return (userQuery.data ?? []).map((item) => ({
        series: item.username || 'Unknown',
        created_at: Number(item.created_at) || 0,
        count: Number(item.cache_stats_count) || 0,
        prompt_tokens: Number(item.prompt_tokens) || 0,
        cache_read_tokens: Number(item.cache_read_tokens) || 0,
        cache_creation_tokens: Number(item.cache_creation_tokens) || 0,
        cache_hit_count: Number(item.cache_hit_count) || 0,
      }))
    }
    return props.data.map((item) => ({
      series: item.model_name || 'Unknown',
      created_at: Number(item.created_at) || 0,
      count: Number(item.cache_stats_count) || 0,
      prompt_tokens: Number(item.prompt_tokens) || 0,
      cache_read_tokens: Number(item.cache_read_tokens) || 0,
      cache_creation_tokens: Number(item.cache_creation_tokens) || 0,
      cache_hit_count: Number(item.cache_hit_count) || 0,
    }))
  }, [
    dimension,
    channelQuery.data,
    groupQuery.data,
    userQuery.data,
    props.data,
  ])

  // The model dimension renders the parent-fetched data; every other
  // dimension owns a query whose fetch/error state drives the chart shell.
  let dimensionFetchState: { isFetching: boolean; isError: boolean } | undefined
  if (dimension === 'channel') {
    dimensionFetchState = channelQuery
  } else if (dimension === 'group') {
    dimensionFetchState = groupQuery
  } else if (dimension === 'user') {
    dimensionFetchState = userQuery
  }
  const loading = dimensionFetchState?.isFetching ?? Boolean(props.loading)
  const remoteError = dimensionFetchState?.isError ?? false

  const spec = useMemo(
    () =>
      processCacheRateChartData(loading ? [] : rows, {
        metric,
        timeGranularity,
        t,
      }),
    [rows, loading, metric, timeGranularity, t]
  )

  // The hit-rate chart only needs request counts in range; the token-based
  // metrics need input tokens to divide by.
  const hasRatePoints =
    !loading &&
    rows.some((row) =>
      metric === 'hit' ? row.count > 0 : row.prompt_tokens > 0
    )
  let chartState = 'ready'
  if (loading) {
    chartState = 'loading'
  } else if (remoteError) {
    chartState = 'error'
  }
  const chartKey = [
    dimension,
    metric,
    chartState,
    rows.length,
    resolvedTheme,
  ].join('-')

  let chartBody: ReactNode = null
  if (loading) {
    chartBody = <Skeleton className='h-full w-full' />
  } else if (remoteError) {
    chartBody = (
      <ErrorState
        title={t('Failed to load cache analytics')}
        className='h-full border-0'
      />
    )
  } else if (!hasRatePoints) {
    chartBody = (
      <EmptyState
        title={t('No cache data available')}
        className='h-full border-0'
      />
    )
  } else if (themeReady) {
    chartBody = (
      <VChart
        key={chartKey}
        spec={{
          ...spec,
          theme: resolvedTheme === 'dark' ? 'dark' : 'light',
          background: 'transparent',
        }}
        option={VCHART_OPTION}
      />
    )
  }

  return (
    <PanelWrapper
      title={t('Cache Rate Analytics')}
      description={
        metric === 'hit'
          ? t('Share of requests served from cache')
          : t('Share of input tokens served from or written to cache')
      }
      className='rounded-lg shadow-none'
      contentClassName='p-2 sm:p-3'
    >
      <div className='flex flex-wrap items-center gap-1.5'>
        <Tabs
          value={dimension}
          onValueChange={(value) => setDimension(value as CacheRateDimension)}
          className='shrink-0'
        >
          <TabsList
            aria-label={t('Cache rate dimension')}
            className='h-auto flex-wrap'
          >
            {DIMENSION_OPTIONS.filter(
              (option) =>
                isAdmin ||
                (option.value !== 'channel' && option.value !== 'user')
            ).map((option) => {
              const Icon = option.icon
              return (
                <TabsTrigger
                  key={option.value}
                  value={option.value}
                  className='gap-1.5 px-2.5 text-xs'
                >
                  <Icon data-icon='inline-start' aria-hidden='true' />
                  {t(option.labelKey)}
                </TabsTrigger>
              )
            })}
          </TabsList>
        </Tabs>
        <Tabs
          value={metric}
          onValueChange={(value) => setMetric(value as CacheRateMetric)}
          className='shrink-0'
        >
          <TabsList
            aria-label={t('Cache rate metric')}
            className='h-auto flex-wrap'
          >
            {METRIC_OPTIONS.map((option) => (
              <TabsTrigger
                key={option.value}
                value={option.value}
                className='px-2.5 text-xs'
              >
                {t(option.labelKey)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      </div>
      <div className='h-[300px] p-1.5 sm:h-96 sm:p-2'>{chartBody}</div>
    </PanelWrapper>
  )
}
