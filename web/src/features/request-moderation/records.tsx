import { useQuery } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { ChevronDown, Filter, RotateCcw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'

import { moderationGet, moderationKey, useModerationPermission } from './api'
import { ModerationDetail } from './record-detail'
import { statusLabel } from './status'
import { ModerationStatusBadge } from './status-badge'
import { ModerationTable } from './table'
import type { ModerationTask, Page } from './types'

export function ModerationRecords(props: {
  initialView?: string
  initialFilters?: Record<string, string | boolean>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const violations = props.initialView === 'violations'
  const [filterOpen, setFilterOpen] = useState(false)
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 20 })
  const [filters, setFilters] = useState<Record<string, string | boolean>>(
    props.initialFilters ?? {
      view: props.initialView ?? '',
      review_only: false,
      test: 'exclude',
    }
  )
  const [active, setActive] =
    useState<Record<string, string | boolean>>(filters)
  const [selected, setSelected] = useState<number | null>(null)
  const canView = useModerationPermission('body')
  const [periodEnd, setPeriodEnd] = useState(() =>
    Math.floor(Date.now() / 1000)
  )
  const hours = Number(active.hours) || 24
  const params = {
    ...active,
    start:
      active.start || (active.finished_start ? 0 : periodEnd - hours * 3600),
    end: active.end || 0,
    page: pagination.pageIndex + 1,
    size: pagination.pageSize,
  }
  const query = useQuery({
    queryKey: [...moderationKey, 'records', params],
    queryFn: () => moderationGet<Page<ModerationTask>>('/records', params),
    refetchInterval: 5000,
  })
  const columns: ColumnDef<ModerationTask, unknown>[] = [
    {
      accessorKey: 'created_at',
      header: t('Time'),
      cell: ({ row }) => (
        <span className='tabular-nums'>
          {new Date(row.original.created_at * 1000).toLocaleString(locale)}
        </span>
      ),
    },
    {
      accessorKey: 'id',
      header: t('Record and user'),
      cell: ({ row }) => (
        <div className='space-y-0.5'>
          <div className='font-medium'>#{row.original.id}</div>
          <div className='text-muted-foreground text-xs'>
            {t('User')} #{row.original.user_id}
            {row.original.is_test && (
              <Badge className='ml-1' variant='outline'>
                {t('Test')}
              </Badge>
            )}
          </div>
        </div>
      ),
    },
    {
      accessorKey: 'model',
      header: t('Business channel and model'),
      cell: ({ row }) => (
        <div className='space-y-0.5'>
          <div className='font-medium'>#{row.original.channel_id}</div>
          <div className='text-muted-foreground text-xs'>
            {row.original.model}
          </div>
        </div>
      ),
    },
    ...(violations
      ? ([
          {
            accessorKey: 'severity',
            header: t('Severity'),
            cell: ({ row }) => (
              <ModerationStatusBadge value={row.original.severity} />
            ),
          },
          {
            accessorKey: 'categories',
            header: t('Category'),
            cell: ({ row }) =>
              row.original.categories
                ?.split(',')
                .filter(Boolean)
                .map((value) => statusLabel(value, t))
                .join(', ') || '—',
          },
        ] satisfies ColumnDef<ModerationTask, unknown>[])
      : ([
          {
            accessorKey: 'selection',
            header: t('Review trigger'),
            cell: ({ row }) => (
              <ModerationStatusBadge value={row.original.selection} />
            ),
          },
        ] satisfies ColumnDef<ModerationTask, unknown>[])),
    {
      accessorKey: 'status',
      header: t('Status'),
      cell: ({ row }) => <ModerationStatusBadge value={row.original.status} />,
    },
    {
      accessorKey: 'verdict',
      header: t('Machine verdict'),
      cell: ({ row }) => <ModerationStatusBadge value={row.original.verdict} />,
    },
    {
      accessorKey: 'human_verdict',
      header: t('Human verdict'),
      cell: ({ row }) => (
        <ModerationStatusBadge value={row.original.human_verdict} />
      ),
    },
    {
      accessorKey: 'complete',
      header: t('Coverage or failure reason'),
      cell: ({ row }) => {
        const task = row.original
        if (task.error) {
          return (
            <span className='block max-w-52 whitespace-normal'>
              {statusLabel(task.error, t)}
            </span>
          )
        }
        return task.complete ? t('Complete') : t('Partial')
      },
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => (
        <Button
          variant='ghost'
          disabled={!canView}
          onClick={() => setSelected(row.original.id)}
        >
          {t('Details')}
        </Button>
      ),
    },
  ]
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h2 className='text-lg font-semibold'>
          {violations ? t('Violating requests') : t('Moderation records')}
        </h2>
        <NativeSelect
          aria-label={t('Time range')}
          value={hours}
          onChange={(event) => {
            const next = {
              ...active,
              hours: event.target.value,
              start: '',
              end: '',
              finished_start: '',
              finished_end: '',
            }
            setPeriodEnd(Math.floor(Date.now() / 1000))
            setActive(next)
            setFilters(next)
            setPagination((value) => ({ ...value, pageIndex: 0 }))
          }}
        >
          <NativeSelectOption value={24}>
            {t('Last 24 hours')}
          </NativeSelectOption>
          <NativeSelectOption value={168}>
            {t('Last 7 days')}
          </NativeSelectOption>
        </NativeSelect>
      </div>
      <div
        className='flex flex-wrap gap-2'
        role='group'
        aria-label={t('Moderation records')}
      >
        {(violations
          ? [
              { value: '', label: t('All') },
              { value: 'pending', label: t('Needs review only') },
              { value: 'violation', label: t('Confirmed violations') },
              { value: 'safe', label: t('False positives') },
            ]
          : [
              { value: '', label: t('All') },
              { value: 'review', label: t('Needs review only') },
              { value: 'failed', label: t('Final failures') },
              { value: 'waiting', label: t('Waiting for retry') },
              { value: 'upstream_blocked', label: t('Upstream safety blocks') },
            ]
        ).map((view) => {
          let current = String(active.view ?? '')
          if (violations) current = String(active.human_verdict ?? '')
          else if (active.status === 'failed') current = 'failed'
          else if (active.review_only) current = 'review'
          return (
            <Button
              key={view.value}
              variant={current === view.value ? 'secondary' : 'outline'}
              aria-pressed={current === view.value}
              onClick={() => {
                const next = {
                  ...active,
                  view: violations ? 'violations' : '',
                  review_only: false,
                  status: '',
                  error: '',
                  human_verdict: '',
                }
                if (violations) next.human_verdict = view.value
                else if (view.value === 'failed') next.status = 'failed'
                else if (view.value === 'review') next.review_only = true
                else next.view = view.value
                setActive(next)
                setFilters(next)
                setPagination((value) => ({ ...value, pageIndex: 0 }))
              }}
            >
              {view.label}
            </Button>
          )
        })}
      </div>
      {active.finished_start && (
        <p className='text-muted-foreground text-xs'>
          {t('By task completion time')} ·{' '}
          {new Date(Number(active.finished_start) * 1000).toLocaleString(
            locale
          )}{' '}
          –{' '}
          {new Date(Number(active.finished_end) * 1000).toLocaleString(locale)}
        </p>
      )}
      {active.view === 'upstream_blocked' && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'An upstream block is a signal for review, not a confirmed violation.'
          )}
        </p>
      )}
      {active.view === 'waiting' && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'Unavailable review channels retry every five minutes until retention expires. No violation is inferred from a review failure.'
          )}
        </p>
      )}
      <Collapsible
        open={filterOpen}
        onOpenChange={setFilterOpen}
        className='rounded-xl border'
      >
        <div className='flex flex-wrap items-center justify-between gap-3 p-3'>
          <Label className='flex items-center gap-2'>
            <Checkbox
              checked={active.review_only === true}
              onCheckedChange={(checked) => {
                const next = { ...active, review_only: checked === true }
                setFilters((current) => ({
                  ...current,
                  review_only: checked === true,
                }))
                setActive(next)
                setPagination((value) => ({ ...value, pageIndex: 0 }))
              }}
            />
            {t('Needs review only')}
          </Label>
          <CollapsibleTrigger render={<Button variant='outline' size='sm' />}>
            <Filter className='size-4' />
            {t('Filters')}
            <ChevronDown className='size-4' />
          </CollapsibleTrigger>
        </div>
        <CollapsibleContent>
          <form
            className='grid gap-4 border-t p-4 sm:grid-cols-2 lg:grid-cols-4 [&>div]:space-y-2'
            onSubmit={(event) => {
              event.preventDefault()
              setPeriodEnd(Math.floor(Date.now() / 1000))
              setActive(filters)
              setPagination((value) => ({ ...value, pageIndex: 0 }))
            }}
          >
            {(
              [
                ['user_id', t('User ID')],
                ['token_id', t('Token ID')],
                ['channel_id', t('Channel ID')],
                ['policy_id', t('Policy ID')],
              ] as const
            ).map(([key, label]) => (
              <div key={key}>
                <Label htmlFor={`filter-${key}`}>{label}</Label>
                <Input
                  id={`filter-${key}`}
                  type='number'
                  min={1}
                  value={String(filters[key] ?? '')}
                  onChange={(e) =>
                    setFilters({ ...filters, [key]: e.target.value })
                  }
                />
              </div>
            ))}
            {[
              ['request_id', t('Request ID')],
              ['model', t('Model')],
            ].map(([key, label]) => (
              <div key={key}>
                <Label htmlFor={`filter-${key}`}>{label}</Label>
                <Input
                  id={`filter-${key}`}
                  value={String(filters[key] ?? '')}
                  onChange={(event) =>
                    setFilters({ ...filters, [key]: event.target.value })
                  }
                />
              </div>
            ))}
            <div>
              <Label htmlFor='filter-trigger'>{t('Review trigger')}</Label>
              <NativeSelect
                id='filter-trigger'
                className='w-full'
                value={String(filters.selection ?? '')}
                onChange={(event) =>
                  setFilters({ ...filters, selection: event.target.value })
                }
              >
                <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
                {[
                  'keyword',
                  'sample',
                  'user_coverage',
                  'upstream_blocked',
                  'coverage_incomplete',
                  'attachment',
                  'parse_failed',
                ].map((value) => (
                  <NativeSelectOption key={value} value={value}>
                    {statusLabel(value, t)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            {violations ? (
              <div>
                <Label htmlFor='filter-severity'>{t('Severity')}</Label>
                <NativeSelect
                  id='filter-severity'
                  className='w-full'
                  value={String(filters.severity ?? '')}
                  onChange={(event) =>
                    setFilters({ ...filters, severity: event.target.value })
                  }
                >
                  <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
                  {['low', 'medium', 'high'].map((value) => (
                    <NativeSelectOption key={value} value={value}>
                      {statusLabel(value, t)}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            ) : (
              <div>
                <Label htmlFor='filter-tests'>{t('Test records')}</Label>
                <NativeSelect
                  id='filter-tests'
                  className='w-full'
                  value={String(filters.test ?? 'exclude')}
                  onChange={(event) =>
                    setFilters({ ...filters, test: event.target.value })
                  }
                >
                  <NativeSelectOption value='exclude'>
                    {t('User requests')}
                  </NativeSelectOption>
                  <NativeSelectOption value='only'>
                    {t('Test')}
                  </NativeSelectOption>
                  <NativeSelectOption value='all'>
                    {t('All')}
                  </NativeSelectOption>
                </NativeSelect>
              </div>
            )}
            <div>
              <Label htmlFor='filter-status'>{t('Status')}</Label>
              <NativeSelect
                id='filter-status'
                className='w-full'
                value={String(filters.status ?? '')}
                onChange={(e) =>
                  setFilters({ ...filters, status: e.target.value })
                }
              >
                <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
                {[
                  'pending',
                  'running',
                  'retry',
                  'paused',
                  'budget_paused',
                  'completed',
                  'failed',
                  'expired',
                ].map((value) => (
                  <NativeSelectOption key={value} value={value}>
                    {statusLabel(value, t)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            <div>
              <Label htmlFor='filter-category'>{t('Category')}</Label>
              <NativeSelect
                id='filter-category'
                className='w-full'
                value={String(filters.category ?? '')}
                onChange={(e) =>
                  setFilters({ ...filters, category: e.target.value })
                }
              >
                <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
                {[
                  'jailbreak',
                  'malicious_cyber',
                  'unauthorized_access',
                  'other',
                ].map((value) => (
                  <NativeSelectOption key={value} value={value}>
                    {statusLabel(value, t)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            {(
              [
                ['start', t('Start time')],
                ['end', t('End time')],
              ] as const
            ).map(([key, label]) => (
              <div key={key}>
                <Label htmlFor={`filter-${key}`}>{label}</Label>
                <Input
                  id={`filter-${key}`}
                  type='datetime-local'
                  value={
                    filters[key]
                      ? new Date(
                          Number(filters[key]) * 1000 -
                            new Date(
                              Number(filters[key]) * 1000
                            ).getTimezoneOffset() *
                              60000
                        )
                          .toISOString()
                          .slice(0, 16)
                      : ''
                  }
                  onChange={(e) =>
                    setFilters({
                      ...filters,
                      [key]: e.target.value
                        ? String(
                            Math.floor(
                              new Date(e.target.value).getTime() / 1000
                            )
                          )
                        : '',
                    })
                  }
                />
              </div>
            ))}
            <div className='flex flex-wrap items-end gap-2 sm:col-span-2 lg:col-span-4'>
              <Button type='submit'>
                <Filter className='size-4' />
                {t('Filter')}
              </Button>
              <Button
                type='reset'
                variant='outline'
                onClick={() => {
                  const next = {
                    review_only: false,
                    test: 'exclude',
                    view: props.initialView ?? '',
                  }
                  setFilters(next)
                  setActive(next)
                  setPagination((value) => ({ ...value, pageIndex: 0 }))
                }}
              >
                <RotateCcw className='size-4' />
                {t('Reset')}
              </Button>
            </div>
          </form>
        </CollapsibleContent>
      </Collapsible>
      {query.isError ? (
        <ErrorState onRetry={() => query.refetch()} />
      ) : (
        <ModerationTable
          mobileCards
          items={query.data?.items ?? []}
          columns={columns}
          total={query.data?.total ?? 0}
          pagination={pagination}
          onPaginationChange={setPagination}
          loading={query.isPending}
        />
      )}
      {selected !== null && (
        <ModerationDetail id={selected} onClose={() => setSelected(null)} />
      )}
    </div>
  )
}
