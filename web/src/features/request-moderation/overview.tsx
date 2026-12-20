import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  AlertTriangle,
  Database,
  FileSearch,
  Hash,
  ShieldCheck,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from 'recharts'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { StatCard } from '@/features/dashboard/components/ui/stat-card'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { moderationGet, moderationKey } from './api'
import { statusLabel } from './status'
import type { CoverageRow, Overview } from './types'

export function ModerationOverview(props: {
  onConfigure?: () => void
  onRecords?: (filters: Record<string, string | boolean>) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [hours, setHours] = useState(24)
  const [allChannels, setAllChannels] = useState(false)
  const query = useQuery({
    queryKey: [...moderationKey, 'overview', hours],
    queryFn: () => moderationGet<Overview>('/overview', { hours }),
    refetchInterval: 30000,
  })
  if (query.isPending) return <LoadingState />
  if (query.isError && !query.data) {
    return <ErrorState onRetry={() => query.refetch()} />
  }
  const data = query.data
  if (!data?.available) {
    return (
      <ErrorState
        title={t('Request moderation is unavailable')}
        description={t(
          'Configure REQUEST_MODERATION_DSN and REQUEST_MODERATION_ENCRYPTION_KEY, then restart the gateway.'
        )}
        onRetry={() => query.refetch()}
      />
    )
  }

  let engineLabel = t('Disabled')
  if (data.config?.enabled) {
    engineLabel = data.healthy
      ? t('Review engine online')
      : t('Request moderation is unavailable')
  }
  const num = (value: number) => formatNumber(value, locale)
  const percent = (part: number, total: number) =>
    total > 0
      ? new Intl.NumberFormat(locale, {
          style: 'percent',
          maximumFractionDigits: 1,
        }).format(part / total)
      : '—'
  const date = (time: number) =>
    time ? new Date(time * 1000).toLocaleString(locale) : '—'
  const count = (...names: string[]) =>
    data.statuses.reduce(
      (sum, item) => (names.includes(item.name) ? sum + item.count : sum),
      0
    )
  const coverage = data.coverage
  const stats = data.dashboard
  const todayUsage = stats?.today_usage
  const channels = [...(coverage?.rows ?? [])].sort(
    (a, b) => b.requests - a.requests || a.id - b.id
  )
  const uncovered = channels.filter(
    (row) => row.status === 1 && row.requests > 0 && row.matched < row.requests
  )
  const stopped = channels.filter((row) => row.policy && row.status !== 1)
  const storage = data.stored_bytes ?? 0
  const capacity = data.config?.max_stored_bytes ?? 0
  const chartConfig = {
    completed: { label: t('Completed'), color: 'var(--chart-1)' },
    failed: { label: t('Failed'), color: 'var(--destructive)' },
  }
  const failureLink = (error: string) =>
    props.onRecords?.({
      status: 'failed',
      error,
      review_only: false,
      test: 'exclude',
      hours: String(hours),
      finished_start: String(stats?.start ?? 0),
      finished_end: String(stats?.end ?? 0),
    })

  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex items-center gap-2'>
          <Badge
            variant={
              data.config?.enabled && data.healthy ? 'secondary' : 'warning'
            }
          >
            <ShieldCheck aria-hidden='true' />
            {engineLabel}
          </Badge>
          <span className='text-muted-foreground text-xs'>
            {t('Updates every 30 seconds')}
          </span>
        </div>
        <NativeSelect
          aria-label={t('Time range')}
          value={hours}
          onChange={(event) => setHours(Number(event.target.value))}
        >
          <NativeSelectOption value={24}>
            {t('Last 24 hours')}
          </NativeSelectOption>
          <NativeSelectOption value={168}>
            {t('Last 7 days')}
          </NativeSelectOption>
        </NativeSelect>
      </div>
      {query.isError && (
        <Alert>
          <AlertTriangle />
          <AlertTitle>{t('Refresh failed')}</AlertTitle>
          <AlertDescription>
            {t('Showing the last available data.')}
          </AlertDescription>
        </Alert>
      )}
      {!data.healthy && (
        <Alert variant='destructive'>
          <AlertTriangle />
          <AlertTitle>
            {t('Moderation database unavailable; requests are allowed')}
          </AlertTitle>
        </Alert>
      )}
      {data.memory_paused && (
        <Alert>
          <AlertTriangle />
          <AlertTitle>
            {t('Moderation paused to protect gateway memory')}
          </AlertTitle>
        </Alert>
      )}
      {capacity > 0 && storage >= capacity * 0.95 && (
        <Alert variant='destructive'>
          <Database />
          <AlertTitle>{t('Moderation storage is almost full')}</AlertTitle>
          <AlertDescription>
            <p>
              {t(
                'New review bodies may be dropped. Check retention and storage capacity; upstream block metadata is still recorded.'
              )}
            </p>
            {num(storage / 1024 ** 3)} / {num(capacity / 1024 ** 3)} GiB
          </AlertDescription>
        </Alert>
      )}
      {data.config?.enabled && data.healthy && uncovered.length > 0 && (
        <Alert className='border-warning/35 bg-warning/10'>
          <AlertTriangle />
          <AlertTitle>
            {t('Traffic falls outside the current review rules')}
          </AlertTitle>
          <AlertDescription>
            <div className='flex flex-wrap items-center gap-2'>
              <span>
                {uncovered
                  .slice(0, 4)
                  .map((row) => `#${row.id}`)
                  .join(' · ')}
                {uncovered.length > 4 ? ' …' : ''}
              </span>
              <span>
                {t('{{count}} requests outside scope', {
                  count: uncovered.reduce(
                    (sum, row) => sum + row.requests - row.matched,
                    0
                  ),
                })}
              </span>
              <Button
                variant='link'
                size='sm'
                render={<a href='#review-channel-coverage' />}
              >
                {t('View coverage')}
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      )}
      <dl className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-2 text-xs'>
        {[
          [t('Latest request in queue'), date(stats?.last_request ?? 0)],
          [t('Latest completed review'), date(stats?.last_completion ?? 0)],
          [
            t('Global pending tasks'),
            num(count('pending', 'retry', 'paused', 'budget_paused')),
          ],
          [t('Running'), num(count('running'))],
          [t('Oldest pending request'), date(data.oldest_pending)],
        ].map(([label, value]) => (
          <div className='flex gap-1.5' key={label}>
            <dt>{label}</dt>
            <dd className='text-foreground font-medium tabular-nums'>
              {value}
            </dd>
          </div>
        ))}
      </dl>
      {!stats ? (
        <ErrorState onRetry={() => query.refetch()} />
      ) : (
        <>
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3 2xl:grid-cols-5'>
            <StatCard
              title={t('Current policy coverage')}
              value={
                coverage ? percent(coverage.matched, coverage.requests) : '—'
              }
              description={
                coverage
                  ? `${num(coverage.matched)} / ${num(coverage.requests)} · ${t('Logged user requests')}`
                  : t('Coverage data unavailable')
              }
              icon={ShieldCheck}
            />
            <StatCard
              title={t('Queued for review')}
              value={num(stats.enqueued)}
              description={t('Requests received in this period')}
              icon={FileSearch}
            />
            <StatCard
              title={t('Final failures')}
              value={num(stats.failed)}
              description={`${percent(stats.failed, stats.completed + stats.failed)} · ${t('Of finished reviews')}`}
              icon={AlertTriangle}
            />
            <StatCard
              title={t('Uncertain')}
              value={num(stats.uncertain)}
              description={`${percent(stats.uncertain, stats.completed)} · ${t('Of completed reviews')}`}
              icon={Activity}
            />
            <div className='min-w-0 sm:col-span-2 2xl:col-span-1'>
              <StatCard
                title={t('Reported tokens today')}
                value={todayUsage ? num(todayUsage.total_tokens) : '—'}
                description={t('Since 00:00 Beijing Time')}
                icon={Hash}
                details={
                  todayUsage && [
                    { label: t('Input'), value: num(todayUsage.input_tokens) },
                    { label: t('Output'), value: num(todayUsage.output_tokens) },
                  ]
                }
              />
            </div>
          </div>
          <div className='grid gap-4 lg:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]'>
            <PanelWrapper
              title={t('Review activity')}
              description={t('By task completion time')}
              className='shadow-none'
            >
              {stats.completed + stats.failed === 0 ? (
                <p className='text-muted-foreground py-8 text-center text-sm'>
                  {t('No moderation activity yet')}
                </p>
              ) : (
                <>
                  <div className='text-muted-foreground mb-2 flex flex-wrap gap-4 text-xs'>
                    <span>
                      <span
                        aria-hidden='true'
                        className='bg-chart-1 mr-1 inline-block size-2 rounded-sm'
                      />
                      {t('Completed')} · {num(stats.completed)}
                    </span>
                    <span>
                      <span
                        aria-hidden='true'
                        className='bg-destructive mr-1 inline-block size-2 rounded-sm'
                      />
                      {t('Failed')} · {num(stats.failed)}
                    </span>
                  </div>
                  <ChartContainer config={chartConfig} className='h-48 w-full'>
                    <BarChart
                      accessibilityLayer
                      data={stats.trend}
                      margin={{ left: 0, right: 4 }}
                    >
                      <CartesianGrid vertical={false} />
                      <XAxis
                        dataKey='time'
                        minTickGap={30}
                        tickFormatter={(time) =>
                          new Intl.DateTimeFormat(
                            locale,
                            hours === 24
                              ? { hour: '2-digit', minute: '2-digit' }
                              : { month: 'numeric', day: 'numeric' }
                          ).format(new Date(time * 1000))
                        }
                      />
                      <YAxis width={40} allowDecimals={false} />
                      <ChartTooltip
                        content={
                          <ChartTooltipContent
                            labelFormatter={(value) => date(Number(value))}
                          />
                        }
                      />
                      <Bar
                        dataKey='completed'
                        stackId='reviews'
                        fill='var(--color-completed)'
                        isAnimationActive={false}
                      />
                      <Bar
                        dataKey='failed'
                        stackId='reviews'
                        fill='var(--color-failed)'
                        isAnimationActive={false}
                      />
                    </BarChart>
                  </ChartContainer>
                </>
              )}
            </PanelWrapper>
            <PanelWrapper
              title={t('Final failure reasons')}
              description={t('Each task is counted once.')}
              className='shadow-none'
            >
              {!stats.failures.length ? (
                <p className='text-muted-foreground py-4 text-sm'>
                  {t('No failures in this period')}
                </p>
              ) : (
                <ul className='divide-y'>
                  {[...stats.failures]
                    .sort((a, b) => b.count - a.count)
                    .map((reason) => (
                      <li
                        className='flex items-center justify-between gap-3 py-2 text-sm'
                        key={reason.name}
                      >
                        <button
                          type='button'
                          className='text-primary text-start hover:underline'
                          onClick={() => failureLink(reason.name)}
                        >
                          {reason.name
                            ? statusLabel(reason.name, t)
                            : t('Unknown')}
                        </button>
                        <b className='tabular-nums'>{num(reason.count)}</b>
                      </li>
                    ))}
                </ul>
              )}
            </PanelWrapper>
          </div>
        </>
      )}
      <div id='review-channel-coverage' className='scroll-mt-20'>
        <PanelWrapper
          title={t('Channel and model coverage')}
          description={t(
            'Current policies applied to successful logged user requests. Channel tests are excluded.'
          )}
          className='shadow-none'
          headerActions={
            props.onConfigure && (
              <Button variant='outline' size='sm' onClick={props.onConfigure}>
                {t('Configure moderation')}
              </Button>
            )
          }
        >
          {!coverage ? (
            <p className='text-muted-foreground text-sm'>
              {t('Coverage data unavailable')}
            </p>
          ) : (
            <div className='space-y-3'>
              {stopped.length > 0 && (
                <p className='text-warning text-xs'>
                  {t('Policies reference stopped or missing channels')} ·{' '}
                  {stopped.map((row) => `#${row.id}`).join(' · ')}
                </p>
              )}
              <StaticDataTable<CoverageRow>
                data={allChannels ? channels : channels.slice(0, 8)}
                getRowKey={(row) => row.id}
                emptyContent={t('No moderation activity yet')}
                columns={[
                  {
                    id: 'channel',
                    header: t('Channel'),
                    cell: (row) => (
                      <span className='font-medium'>
                        #{row.id} {row.name}
                      </span>
                    ),
                  },
                  {
                    id: 'requests',
                    header: t('Logged user requests'),
                    cell: (row) => num(row.requests),
                  },
                  {
                    id: 'scope',
                    header: t('Coverage'),
                    cell: (row) => (
                      <Badge
                        variant={
                          row.status === 1 &&
                          row.policy_enabled &&
                          !row.excluded_models.length
                            ? 'secondary'
                            : 'outline'
                        }
                      >
                        {row.status === 0 && t('Channel missing')}
                        {row.status !== 0 &&
                          row.status !== 1 &&
                          t('Channel disabled')}
                        {row.status === 1 &&
                          !row.policy &&
                          t('No policy assigned')}
                        {row.status === 1 &&
                          row.policy &&
                          !row.policy_enabled &&
                          t('Policy disabled')}
                        {row.status === 1 &&
                          row.policy_enabled &&
                          (row.excluded_models.length
                            ? t('Models outside scope')
                            : t('Covered'))}
                      </Badge>
                    ),
                  },
                  {
                    id: 'policy',
                    header: t('Moderation policy'),
                    cell: (row) => (
                      <div className='space-y-1 whitespace-normal'>
                        <div>{row.policy || '—'}</div>
                        {row.policy && (
                          <div className='text-muted-foreground text-xs'>
                            {row.keyword_count > 0 &&
                              `${t('Keyword matches')} · `}
                            {t('Unmatched sampling (%)')}{' '}
                            {num(row.sample_percent)}%
                            {row.review_interval > 0 &&
                              ` · ${t('Review interval (hours)')} ${num(row.review_interval)}`}
                          </div>
                        )}
                        {row.excluded_models.length > 0 && (
                          <div className='text-warning text-xs'>
                            {row.excluded_models.join(', ')}
                          </div>
                        )}
                      </div>
                    ),
                  },
                ]}
              />
              {channels.length > 8 && (
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => setAllChannels(!allChannels)}
                >
                  {allChannels ? t('Show less') : t('Show all channels')}
                </Button>
              )}
            </div>
          )}
        </PanelWrapper>
      </div>
      <details className='rounded-xl border p-4 text-sm'>
        <summary className='cursor-pointer font-medium'>
          {t('Runtime diagnostics')}
        </summary>
        <dl className='text-muted-foreground mt-3 grid gap-2 sm:grid-cols-2'>
          {[
            [t('Queue tasks on this instance'), num(data.queue_tasks)],
            [
              t('Queue bytes on this instance'),
              `${num(data.queue_bytes / 1024 ** 2)} / ${num((data.config?.queue_bytes ?? 0) / 1024 ** 2)} MiB`,
            ],
            [
              t('Stored review data'),
              `${num(storage / 1024 ** 2)} MiB / ${num(capacity / 1024 ** 3)} GiB`,
            ],
            [
              t('Reserved model calls today (UTC)'),
              `${num(data.budget.calls)} / ${num(data.config?.daily_calls ?? 0)}`,
            ],
            [t('Calls with unknown usage'), num(data.budget.unknown_calls)],
            [t('Upstream safety blocks'), num(data.upstream_blocked ?? 0)],
          ].map(([label, value]) => (
            <div className='flex justify-between gap-3' key={label}>
              <dt>{label}</dt>
              <dd className='tabular-nums'>{value}</dd>
            </div>
          ))}
        </dl>
        {data.counters.length > 0 && (
          <PanelWrapper
            className='mt-3 shadow-none'
            title={t('Monitoring counters (7 days)')}
          >
            <dl className='divide-y text-xs'>
              {Object.entries(
                data.counters.reduce(
                  (totals, item) => {
                    totals[item.name] = (totals[item.name] ?? 0) + item.value
                    return totals
                  },
                  { ...data.local_counters }
                )
              ).map(([name, value]) => (
                <div key={name} className='flex justify-between gap-2 py-1.5'>
                  <dt>{statusLabel(name, t)}</dt>
                  <dd>{num(value)}</dd>
                </div>
              ))}
            </dl>
          </PanelWrapper>
        )}
      </details>
    </div>
  )
}
