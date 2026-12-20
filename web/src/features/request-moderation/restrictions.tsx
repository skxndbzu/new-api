import { useQuery } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'

import {
  moderationGet,
  moderationKey,
  useModerationMutation,
  useModerationPermission,
} from './api'
import { ModerationDetail } from './record-detail'
import { RestrictionEditor } from './restriction-editor'
import { ModerationTable } from './table'
import type { Page, Restriction } from './types'

export function ModerationRestrictions() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [filters, setFilters] = useState({
    subject: '',
    subject_id: '',
    channel_id: '',
  })
  const [activeFilters, setActiveFilters] = useState(filters)
  const [state, setState] = useState('active')
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 20 })
  const [editing, setEditing] = useState<Partial<Restriction> | null>(null)
  const [releasing, setReleasing] = useState<Restriction | null>(null)
  const [record, setRecord] = useState<number | null>(null)
  const canRestrict = useModerationPermission('restrict')
  const canView = useModerationPermission('body')
  const params = {
    state,
    ...activeFilters,
    page: pagination.pageIndex + 1,
    size: pagination.pageSize,
  }
  const query = useQuery({
    queryKey: [...moderationKey, 'restrictions', params],
    queryFn: () => moderationGet<Page<Restriction>>('/restrictions', params),
  })
  const release = useModerationMutation<Restriction & { release: boolean }>(
    '/restrictions'
  )
  const columns: ColumnDef<Restriction, unknown>[] = [
    {
      accessorKey: 'subject',
      header: t('Restriction subject'),
      cell: ({ row }) => (
        <strong>
          {row.original.subject === 'user' ? t('User') : t('Token')} #
          {row.original.subject_id}
        </strong>
      ),
    },
    { accessorKey: 'channel_id', header: t('Channel ID') },
    {
      id: 'state',
      header: t('Status'),
      cell: ({ row }) => {
        if (row.original.released_at) {
          return <Badge variant='secondary'>{t('Restriction released')}</Badge>
        }
        if (
          row.original.expires_at &&
          row.original.expires_at * 1000 <= Date.now()
        ) {
          return <Badge variant='outline'>{t('Expired')}</Badge>
        }
        return <Badge variant='destructive'>{t('Active')}</Badge>
      },
    },
    {
      accessorKey: 'created_at',
      header: t('Created At'),
      cell: ({ row }) =>
        new Date(row.original.created_at * 1000).toLocaleString(locale),
    },
    { accessorKey: 'reason', header: t('Reason') },
    {
      accessorKey: 'expires_at',
      header: t('Expiration time'),
      cell: ({ row }) =>
        row.original.expires_at
          ? new Date(row.original.expires_at * 1000).toLocaleString(locale)
          : t('Permanent'),
    },
    {
      accessorKey: 'automatic',
      header: t('Source'),
      cell: ({ row }) =>
        row.original.automatic ? t('Automatic') : t('Manual'),
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => (
        <div className='flex gap-2'>
          <Button
            size='sm'
            variant='outline'
            disabled={!canRestrict || Boolean(row.original.released_at)}
            onClick={() => setEditing(row.original)}
          >
            {t('Edit')}
          </Button>
          <Button
            size='sm'
            variant='outline'
            disabled={!canRestrict || Boolean(row.original.released_at)}
            onClick={() => setReleasing(row.original)}
          >
            {t('Release restriction')}
          </Button>
          {row.original.source_task_id > 0 && (
            <Button
              size='sm'
              variant='ghost'
              disabled={!canView}
              onClick={() => setRecord(row.original.source_task_id)}
            >
              {t('Source record')}
            </Button>
          )}
        </div>
      ),
    },
  ]
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h2 className='text-lg font-semibold'>{t('Restrictions')}</h2>
        <Button disabled={!canRestrict} onClick={() => setEditing({})}>
          {t('Add restriction')}
        </Button>
      </div>
      <form
        className='bg-card flex flex-wrap items-center gap-3 rounded-xl border p-3'
        onSubmit={(event) => {
          event.preventDefault()
          setActiveFilters(filters)
          setPagination((value) => ({ ...value, pageIndex: 0 }))
        }}
      >
        <NativeSelect
          aria-label={t('Status')}
          value={state}
          onChange={(e) => {
            setState(e.target.value)
            setPagination((value) => ({ ...value, pageIndex: 0 }))
          }}
        >
          <NativeSelectOption value='active'>{t('Active')}</NativeSelectOption>
          <NativeSelectOption value='expired'>
            {t('Expired')}
          </NativeSelectOption>
          <NativeSelectOption value='released'>
            {t('Restriction released')}
          </NativeSelectOption>
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
        </NativeSelect>
        <NativeSelect
          aria-label={t('Restriction subject')}
          value={filters.subject}
          onChange={(event) =>
            setFilters({ ...filters, subject: event.target.value })
          }
        >
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
          <NativeSelectOption value='user'>{t('User')}</NativeSelectOption>
          <NativeSelectOption value='token'>{t('Token')}</NativeSelectOption>
        </NativeSelect>
        <Input
          className='w-40'
          type='number'
          min={1}
          aria-label={t('User or token ID')}
          placeholder={t('User or token ID')}
          value={filters.subject_id}
          onChange={(event) =>
            setFilters({ ...filters, subject_id: event.target.value })
          }
        />
        <Input
          className='w-36'
          type='number'
          min={1}
          aria-label={t('Channel ID')}
          placeholder={t('Channel ID')}
          value={filters.channel_id}
          onChange={(event) =>
            setFilters({ ...filters, channel_id: event.target.value })
          }
        />
        <Button type='submit'>{t('Filter')}</Button>
      </form>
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
      {editing && (
        <RestrictionEditor
          restriction={editing}
          onClose={() => setEditing(null)}
        />
      )}
      {record !== null && (
        <ModerationDetail id={record} onClose={() => setRecord(null)} />
      )}
      <ConfirmDialog
        open={Boolean(releasing)}
        onOpenChange={(open) => {
          if (!open) setReleasing(null)
        }}
        title={t('Release restriction')}
        desc={t(
          'Old evidence will not immediately recreate an automatic restriction after release.'
        )}
        confirmText={t('Release restriction')}
        isLoading={release.isPending}
        handleConfirm={() => {
          if (releasing) {
            release.mutate(
              { ...releasing, release: true, expires_at: 0 },
              { onSuccess: () => setReleasing(null) }
            )
          }
        }}
      >
        {releasing && (
          <dl className='bg-muted/40 grid gap-2 rounded-lg p-3 text-sm'>
            <div>
              <dt className='text-muted-foreground'>
                {t('Restriction subject')}
              </dt>
              <dd>
                {releasing.subject === 'user' ? t('User') : t('Token')} #
                {releasing.subject_id}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Channel')}</dt>
              <dd>#{releasing.channel_id}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Reason')}</dt>
              <dd className='break-words'>{releasing.reason}</dd>
            </div>
          </dl>
        )}
      </ConfirmDialog>
    </div>
  )
}
