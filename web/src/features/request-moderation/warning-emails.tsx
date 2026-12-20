import { useQuery } from '@tanstack/react-query'
import type { ColumnDef } from '@tanstack/react-table'
import { FileSearch, Mail } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'

import { moderationGet, moderationKey, useModerationPermission } from './api'
import { ModerationDetail } from './record-detail'
import { statusLabel } from './status'
import { ModerationStatusBadge } from './status-badge'
import { ModerationTable } from './table'
import type { Page } from './types'

interface WarningEmail {
  id: number
  task_id: number
  user_id: number
  status: string
  error: string
  created_at: number
  updated_at: number
}

interface WarningEmailPage extends Page<WarningEmail> {
  usernames: Record<string, string>
}

export function ModerationWarningEmails() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [status, setStatus] = useState('succeeded')
  const [createdHours, setCreatedHours] = useState(0)
  const [selectedDelivery, setSelectedDelivery] = useState<WarningEmail | null>(
    null
  )
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000))
  const [userInput, setUserInput] = useState('')
  const [userID, setUserID] = useState('')
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 20 })
  const [record, setRecord] = useState<number | null>(null)
  const canView = useModerationPermission('body')
  const params = {
    status,
    ...(createdHours ? { start: now - createdHours * 3600 } : {}),
    user_id: userID,
    page: pagination.pageIndex + 1,
    size: pagination.pageSize,
  }
  const query = useQuery({
    queryKey: [...moderationKey, 'warning_emails', params],
    queryFn: () => moderationGet<WarningEmailPage>('/warning_emails', params),
    refetchInterval: 10_000,
  })
  const statusLabels: Record<string, string> = {
    succeeded: t('Sent'),
    pending: t('Queued'),
    running: t('Sending...'),
    failed: t('Failed'),
    skipped: t('Skipped'),
    action_unknown: t('Result unknown'),
  }
  const columns: ColumnDef<WarningEmail, unknown>[] = [
    {
      accessorKey: 'user_id',
      header: t('User'),
      cell: ({ row }) => (
        <div className='min-w-32 space-y-1'>
          {query.data?.usernames[row.original.user_id] && (
            <div
              className='max-w-56 truncate font-medium'
              title={query.data.usernames[row.original.user_id]}
            >
              {query.data.usernames[row.original.user_id]}
            </div>
          )}
          <div className='text-muted-foreground text-xs'>
            {t('User ID')}: {row.original.user_id}
          </div>
        </div>
      ),
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      cell: ({ row }) => (
        <div className='space-y-1.5'>
          <ModerationStatusBadge
            value={row.original.status}
            label={statusLabels[row.original.status]}
          />
        </div>
      ),
    },
    {
      id: 'sent_at',
      header: t('Sent at'),
      cell: ({ row }) =>
        row.original.status === 'succeeded' ? (
          new Date(row.original.updated_at * 1000).toLocaleString(locale)
        ) : (
          <span className='text-muted-foreground'>—</span>
        ),
    },
    {
      accessorKey: 'created_at',
      header: t('Created At'),
      cell: ({ row }) =>
        new Date(row.original.created_at * 1000).toLocaleString(locale),
    },
    {
      id: 'source',
      header: t('Source record'),
      cell: ({ row }) =>
        canView ? (
          <Button
            variant='ghost'
            size='sm'
            onClick={() => setRecord(row.original.task_id)}
            aria-label={`${t('Source record')} #${row.original.task_id}`}
          >
            <FileSearch className='size-3.5' />#{row.original.task_id}
          </Button>
        ) : (
          <span className='text-muted-foreground'>#{row.original.task_id}</span>
        ),
    },
    {
      id: 'delivery',
      header: t('Delivery details'),
      cell: ({ row }) =>
        row.original.error ? (
          <Button
            variant='ghost'
            size='sm'
            className='text-primary'
            onClick={() => setSelectedDelivery(row.original)}
          >
            {t('Delivery details')}
          </Button>
        ) : (
          '—'
        ),
    },
  ]
  return (
    <div className='space-y-4'>
      <h2 className='text-lg font-semibold'>{t('Warning emails')}</h2>
      <p className='text-muted-foreground text-sm'>
        {t(
          'See who received a warning and open the source record for context. Sent means accepted by the mail server, not confirmed delivery or reading.'
        )}
      </p>
      <form
        className='bg-card flex flex-wrap items-end gap-3 rounded-xl border p-3'
        onSubmit={(event) => {
          event.preventDefault()
          setNow(Math.floor(Date.now() / 1000))
          setUserID(userInput.trim())
          setPagination((value) => ({ ...value, pageIndex: 0 }))
        }}
      >
        <div className='space-y-2'>
          <Label htmlFor='warning-email-status'>{t('Status')}</Label>
          <NativeSelect
            id='warning-email-status'
            value={status}
            onChange={(event) => {
              setStatus(event.target.value)
              setPagination((value) => ({ ...value, pageIndex: 0 }))
            }}
          >
            <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
            {Object.entries(statusLabels).map(([value, label]) => (
              <NativeSelectOption key={value} value={value}>
                {label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <div className='space-y-2'>
          <Label htmlFor='warning-email-user'>{t('User ID')}</Label>
          <Input
            id='warning-email-user'
            className='w-44'
            inputMode='numeric'
            pattern='[0-9]*'
            value={userInput}
            onChange={(event) => setUserInput(event.target.value)}
          />
        </div>
        <div className='space-y-2'>
          <Label htmlFor='warning-email-period'>{t('Created At')}</Label>
          <NativeSelect
            id='warning-email-period'
            value={createdHours}
            onChange={(event) => {
              setCreatedHours(Number(event.target.value))
              setNow(Math.floor(Date.now() / 1000))
              setPagination((value) => ({ ...value, pageIndex: 0 }))
            }}
          >
            <NativeSelectOption value={0}>{t('All')}</NativeSelectOption>
            <NativeSelectOption value={24}>
              {t('Last 24 hours')}
            </NativeSelectOption>
            <NativeSelectOption value={168}>
              {t('Last 7 days')}
            </NativeSelectOption>
          </NativeSelect>
        </div>
        <Button type='submit' variant='outline'>
          {t('Search')}
        </Button>
        {(userID ||
          userInput ||
          createdHours > 0 ||
          status !== 'succeeded') && (
          <Button
            type='button'
            variant='ghost'
            onClick={() => {
              setUserInput('')
              setUserID('')
              setStatus('succeeded')
              setCreatedHours(0)
              setPagination((value) => ({ ...value, pageIndex: 0 }))
            }}
          >
            {t('Reset')}
          </Button>
        )}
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
          emptyState={
            <EmptyState
              icon={Mail}
              title={t('No warning emails found')}
              description={t(
                'No warning emails match these filters. Try another status or user.'
              )}
            />
          }
        />
      )}
      {selectedDelivery && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setSelectedDelivery(null)
          }}
          title={t('Delivery details')}
          footer={
            <Button variant='outline' onClick={() => setSelectedDelivery(null)}>
              {t('Close')}
            </Button>
          }
        >
          <div className='space-y-4'>
            <Alert
              variant={
                selectedDelivery.status === 'failed' ? 'destructive' : 'default'
              }
            >
              <Mail />
              <AlertTitle>{statusLabels[selectedDelivery.status]}</AlertTitle>
              <AlertDescription>
                {statusLabel(selectedDelivery.error, t)}
              </AlertDescription>
            </Alert>
            <dl className='grid gap-3 text-sm sm:grid-cols-2'>
              <div>
                <dt className='text-muted-foreground'>{t('User')}</dt>
                <dd>
                  {query.data?.usernames[selectedDelivery.user_id]} #
                  {selectedDelivery.user_id}
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Created At')}</dt>
                <dd>
                  {new Date(selectedDelivery.created_at * 1000).toLocaleString(
                    locale
                  )}
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Source record')}</dt>
                <dd>#{selectedDelivery.task_id}</dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Error')}</dt>
                <dd className='font-mono break-all'>
                  {selectedDelivery.error}
                </dd>
              </div>
            </dl>
            {canView && (
              <Button
                variant='outline'
                onClick={() => {
                  setRecord(selectedDelivery.task_id)
                  setSelectedDelivery(null)
                }}
              >
                {t('Source record')}
              </Button>
            )}
          </div>
        </Dialog>
      )}
      {record !== null && (
        <ModerationDetail id={record} onClose={() => setRecord(null)} />
      )}
    </div>
  )
}
