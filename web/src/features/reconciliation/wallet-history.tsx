import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatReconciliationUSD } from '@/lib/currency'
import { requireServerSuccess } from '@/lib/server-error-message'

type Movement = {
  id: number
  user_id: number
  recorded_at: number
  balance_before: number
  balance_after: number
  checked_at: number | null
  difference: number
  source: string
  reason: string
}

export function WalletHistory({
  day,
  initialUser = '',
  expanded = false,
  quotaPerUSD = 0,
}: {
  day: string
  initialUser?: string
  expanded?: boolean
  quotaPerUSD?: number
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const quotaUSD = (value: number) =>
    quotaPerUSD > 0 ? formatReconciliationUSD(value / quotaPerUSD, locale) : '—'
  const [open, setOpen] = useState(expanded)
  const [user, setUser] = useState(initialUser)
  const [pages, setPages] = useState([0])
  const cursor = pages.at(-1) ?? 0
  const query = useQuery({
    queryKey: ['reconciliation', day, 'wallet', user, cursor],
    enabled: open,
    queryFn: async () => {
      const response = await api.get<{
        success: boolean
        data: { rows: Movement[]; next_cursor: number }
      }>('/api/reconciliation/wallet', {
        params: { day, user_id: user || '0', before_id: cursor },
      })
      return requireServerSuccess(response.data).data
    },
  })
  return (
    <section className='mt-4 grid gap-3'>
      <Button
        variant='outline'
        className='w-fit'
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {t('Wallet')} · {t('Details')}
      </Button>
      {open && (
        <>
          <form
            className='flex items-center gap-2'
            onSubmit={(e) => {
              e.preventDefault()
              setUser(
                String(
                  new FormData(e.currentTarget).get('user_id') ?? ''
                ).trim()
              )
              setPages([0])
            }}
          >
            <Label htmlFor='wallet-history-user'>{t('User ID')}</Label>
            <Input
              className='max-w-40'
              id='wallet-history-user'
              name='user_id'
              type='number'
              step={1}
              min={1}
              defaultValue={initialUser}
              placeholder={t('All users')}
            />
            <Button type='submit'>{t('Search')}</Button>
          </form>
          {query.isPending && <p>{t('Loading...')}</p>}
          {query.isError && (
            <p role='alert'>
              {query.error.message}{' '}
              <Button variant='link' onClick={() => void query.refetch()}>
                {t('Retry')}
              </Button>
            </p>
          )}
          {query.data && (
            <>
              <StaticDataTable
                data={query.data.rows}
                emptyContent={t('No data')}
                getRowKey={(r) => r.id}
                columns={[
                  {
                    id: 'time',
                    header: t('Time'),
                    cell: (r) =>
                      new Date(r.recorded_at * 1000).toLocaleTimeString(
                        locale,
                        { timeZone: 'Asia/Shanghai', hour12: false }
                      ),
                  },
                  { id: 'user', header: t('User ID'), cell: (r) => r.user_id },
                  {
                    id: 'balance',
                    header: t('Balance'),
                    cell: (r) =>
                      `${quotaUSD(r.balance_before)} → ${quotaUSD(r.balance_after)}`,
                  },
                  {
                    id: 'difference',
                    header: t('Difference'),
                    cell: (r) =>
                      r.checked_at ? quotaUSD(r.difference) : t('Pending'),
                  },
                  {
                    id: 'source',
                    header: t('Source'),
                    cell: (r) => (
                      <span className='break-all'>{r.source || '—'}</span>
                    ),
                  },
                  {
                    id: 'reason',
                    header: t('Reason'),
                    cell: (r) => r.reason || '—',
                  },
                ]}
              />
              <div className='flex gap-2'>
                <Button
                  variant='outline'
                  disabled={pages.length === 1}
                  onClick={() => setPages((p) => p.slice(0, -1))}
                >
                  {t('Previous page')}
                </Button>
                <Button
                  variant='outline'
                  disabled={!query.data.next_cursor}
                  onClick={() => setPages([...pages, query.data.next_cursor])}
                >
                  {t('Next page')}
                </Button>
              </div>
            </>
          )}
        </>
      )}
    </section>
  )
}
