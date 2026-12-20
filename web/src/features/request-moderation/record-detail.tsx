import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  moderationGet,
  moderationKey,
  useModerationMutation,
  useModerationPermission,
} from './api'
import { RestrictionEditor } from './restriction-editor'
import { statusLabel } from './status'
import { ModerationStatusBadge } from './status-badge'
import type { Detail, Restriction } from './types'

export function ModerationDetail(props: { id: number; onClose: () => void }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [action, setAction] = useState('')
  const [note, setNote] = useState('')
  const [restriction, setRestriction] = useState<Partial<Restriction> | null>(
    null
  )
  const canReview = useModerationPermission('review')
  const canRestrict = useModerationPermission('restrict')
  const detail = useQuery({
    queryKey: [...moderationKey, 'detail', props.id],
    queryFn: () => moderationGet<Detail>(`/records/${props.id}`),
  })
  const review = useModerationMutation<{ verdict: string; note: string }>(
    `/records/${props.id}/review`
  )
  const requeue = useModerationMutation<Record<string, never>>(
    `/records/${props.id}/requeue`
  )
  const data = detail.data
  let actionTitle = t('Confirm violation')
  let actionConfirm = actionTitle
  if (action === 'requeue') {
    actionTitle = t('Review again')
    actionConfirm = actionTitle
  } else if (action === 'safe') {
    actionTitle = t('Mark false positive')
    actionConfirm = t('Confirm correction')
  }
  const latest = data?.history.find((entry) => entry.kind === 'machine')
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={`${t('Moderation record')} #${props.id}`}
      contentClassName='sm:max-w-6xl'
      contentHeight='min(72vh, 820px)'
    >
      {detail.isPending && <LoadingState />}
      {detail.isError && <ErrorState onRetry={() => detail.refetch()} />}
      {data && (
        <div className='space-y-5'>
          {data.task.selection === 'upstream_blocked' && (
            <p className='text-muted-foreground text-sm'>
              {t(
                'An upstream block is a signal for review, not a confirmed violation.'
              )}
            </p>
          )}
          <dl className='bg-muted/30 [&_dt]:text-muted-foreground grid gap-4 rounded-xl border p-4 text-sm sm:grid-cols-2 lg:grid-cols-4 [&_dt]:mb-1 [&_dt]:text-xs'>
            <div>
              <dt>{t('User')}</dt>
              <dd>#{data.task.user_id}</dd>
            </div>
            <div>
              <dt>{t('Business channel and model')}</dt>
              <dd>
                #{data.task.channel_id} · {data.task.model}
              </dd>
            </div>
            <div>
              <dt>{t('Moderation policy')}</dt>
              <dd>{data.policy?.name || `#${data.task.policy_id}`}</dd>
            </div>
            <div>
              <dt>{t('Request ID')}</dt>
              <dd className='font-mono break-all'>{data.task.request_id}</dd>
            </div>
            <div>
              <dt>
                {t('Policy ID')} / {t('Version')}
              </dt>
              <dd>
                {data.task.policy_id} / {data.task.version}
              </dd>
            </div>
            <div>
              <dt>{t('Status')}</dt>
              <dd>
                <ModerationStatusBadge value={data.task.status} />{' '}
                {data.task.is_test && (
                  <Badge variant='outline'>{t('Test')}</Badge>
                )}{' '}
                {statusLabel(data.task.error, t)}
              </dd>
            </div>
            <div>
              <dt>
                {t('Machine verdict')} / {t('Human verdict')}
              </dt>
              <dd>
                <ModerationStatusBadge value={data.task.verdict} /> /{' '}
                <ModerationStatusBadge value={data.task.human_verdict} />
              </dd>
            </div>
            <div>
              <dt>
                {t('Input tokens')} / {t('Output tokens')}
              </dt>
              <dd>
                {formatNumber(data.task.input_tokens, locale)} /{' '}
                {formatNumber(data.task.output_tokens, locale)}
              </dd>
            </div>
          </dl>
          {data.task.unknown_usage > 0 && (
            <p>
              {t('Calls with unknown usage')}:{' '}
              {formatNumber(data.task.unknown_usage, locale)}
            </p>
          )}
          <div className='flex flex-wrap gap-2 rounded-xl border p-3'>
            <Button
              disabled={!canReview || data.task.is_test}
              onClick={() => setAction('violation')}
            >
              {t('Confirm violation')}
            </Button>
            <Button
              variant='outline'
              disabled={!canReview || data.task.is_test}
              onClick={() => setAction('safe')}
            >
              {t('Mark false positive')}
            </Button>
            <Button
              variant='outline'
              disabled={!canReview || !data.content}
              onClick={() => setAction('requeue')}
            >
              {t('Review again')}
            </Button>
            <Button
              variant='destructive'
              disabled={!canRestrict || data.task.is_test}
              onClick={() =>
                setRestriction({
                  subject: 'user',
                  subject_id: data.task.user_id,
                  channel_id: data.task.channel_id,
                  source_task_id: data.task.id,
                })
              }
            >
              {t('Restrict future requests')}
            </Button>
          </div>
          <Tabs
            defaultValue={
              data.task.status === 'failed' ? 'history' : 'evidence'
            }
            className='gap-4'
          >
            <TabsList className='h-auto flex-wrap'>
              <TabsTrigger value='evidence'>
                {t('Request and evidence')}
              </TabsTrigger>
              <TabsTrigger value='history'>{t('Review history')}</TabsTrigger>
              <TabsTrigger value='route'>{t('Channel attempts')}</TabsTrigger>
              <TabsTrigger value='actions'>
                {t('Violation actions')}
              </TabsTrigger>
            </TabsList>
            <TabsContent value='evidence' className='space-y-3'>
              {' '}
              {data.content && !data.content.coverage.complete && (
                <Alert className='border-warning/35 bg-warning/10'>
                  <AlertTitle>{t('Incomplete coverage')}</AlertTitle>
                  <AlertDescription>
                    {data.content.coverage.reasons
                      ?.map((reason) => statusLabel(reason, t))
                      .join(', ')}
                  </AlertDescription>
                </Alert>
              )}
              <div className='grid items-start gap-4 lg:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]'>
                {data.content ? (
                  <section className='space-y-3'>
                    <h2 className='font-semibold'>
                      {t('Coverage')}:{' '}
                      {data.content.coverage.complete
                        ? t('Complete')
                        : t('Partial')}
                    </h2>
                    <p className='text-muted-foreground text-sm break-all'>
                      {data.content.coverage.reasons
                        ?.map((reason) => statusLabel(reason, t))
                        .join(', ')}
                    </p>
                    <p className='text-sm'>
                      {t('Scanned / reviewed bytes')}:{' '}
                      {formatNumber(
                        data.content.coverage.scanned_bytes,
                        locale
                      )}{' '}
                      /{' '}
                      {formatNumber(
                        data.content.coverage.reviewed_bytes,
                        locale
                      )}
                    </p>
                    <p>
                      {t('Keyword matches')}:{' '}
                      {data.content.hits.join(', ') || '—'}
                    </p>
                    {data.content.messages.map((message) => (
                      <article
                        key={message.index}
                        className='bg-muted/20 rounded-xl border p-4'
                      >
                        <p className='mb-2 font-medium'>
                          #{message.index} · {statusLabel(message.role, t)}
                        </p>
                        <pre className='max-h-72 overflow-auto font-sans text-sm break-words whitespace-pre-wrap'>
                          {message.text}
                        </pre>
                        {message.attachment && (
                          <div className='space-y-2 text-sm'>
                            <p>
                              {message.attachment.name || t('Attachment')} ·{' '}
                              {message.attachment.media_type ||
                                message.attachment.kind}
                            </p>
                            {message.attachment.data ? (
                              <Button
                                type='button'
                                variant='outline'
                                onClick={() => {
                                  const attachment = message.attachment
                                  if (!attachment?.data) return
                                  const encoded = attachment.data.split(',')[1]
                                  const bytes = Uint8Array.from(
                                    atob(encoded),
                                    (value) => value.charCodeAt(0)
                                  )
                                  const url = URL.createObjectURL(
                                    new Blob([bytes], {
                                      type: 'application/octet-stream',
                                    })
                                  )
                                  const link = document.createElement('a')
                                  link.href = url
                                  link.download =
                                    attachment.name || 'attachment'
                                  link.click()
                                  URL.revokeObjectURL(url)
                                }}
                              >
                                {t('Download')}
                              </Button>
                            ) : (
                              <p className='text-muted-foreground'>
                                {t(
                                  'Remote attachment content is not retained. Human review is required.'
                                )}
                              </p>
                            )}
                          </div>
                        )}
                      </article>
                    ))}
                  </section>
                ) : (
                  <EmptyState title={t('Moderation content has expired.')} />
                )}
                <PanelWrapper
                  title={t('Review evidence')}
                  className='shadow-none'
                >
                  {latest?.detail?.reason && (
                    <p className='mb-3 text-sm break-words'>
                      {latest.detail.reason}
                    </p>
                  )}
                  {!latest?.detail?.evidence?.length && (
                    <p className='text-muted-foreground text-sm'>
                      {t('No retained evidence')}
                    </p>
                  )}
                  {latest?.detail?.evidence?.map((item) => (
                    <blockquote
                      key={`${item.message_index}:${item.quote}`}
                      className='bg-muted/50 border-primary mt-2 border-s-2 px-3 py-2 text-sm break-words'
                    >
                      <span className='text-muted-foreground text-xs'>
                        {t('Message')} #{item.message_index}
                      </span>
                      <p>{item.quote}</p>
                    </blockquote>
                  ))}
                </PanelWrapper>
              </div>
            </TabsContent>
            <TabsContent value='history'>
              {' '}
              <section className='space-y-3'>
                <h2 className='font-semibold'>{t('Review history')}</h2>
                {data.history.length === 0 && (
                  <EmptyState title={t('No Data')} className='min-h-28' />
                )}
                {data.history.map((entry) => (
                  <article
                    key={entry.id}
                    className='space-y-2 rounded-lg border p-3'
                  >
                    <p>
                      {statusLabel(entry.kind, t)} ·{' '}
                      {statusLabel(entry.verdict, t)} ·{' '}
                      {new Date(entry.created_at * 1000).toLocaleString(locale)}
                    </p>
                    <p className='text-muted-foreground text-xs break-all'>
                      {entry.model} · #{entry.channel_id} · {entry.fingerprint}
                    </p>
                    <p className='whitespace-pre-wrap'>
                      {entry.detail?.reason ?? entry.detail?.note}
                    </p>
                    {entry.detail?.evidence?.map((evidence) => (
                      <blockquote
                        key={`${evidence.message_index}:${evidence.quote}`}
                        className='border-l-2 pl-3 text-sm whitespace-pre-wrap'
                      >
                        #{evidence.message_index}: {evidence.quote}
                      </blockquote>
                    ))}
                  </article>
                ))}
              </section>
            </TabsContent>
            <TabsContent value='route'>
              {' '}
              <section>
                <h2 className='font-semibold'>{t('Channel attempts')}</h2>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Selected means a relay attempt was selected; it does not prove the upstream received the request.'
                  )}
                </p>
                {data.channel_attempts.map((attempt) => (
                  <p key={attempt.id}>
                    #{attempt.number} · {t('Channel')} #{attempt.channel_id} ·{' '}
                    {statusLabel(attempt.outcome, t)} ·{' '}
                    {attempt.status_code || '—'}
                  </p>
                ))}
              </section>
            </TabsContent>
            <TabsContent value='actions'>
              {' '}
              <section className='space-y-3'>
                <h2 className='font-semibold'>{t('Violation actions')}</h2>
                {(data.actions ?? []).length === 0 && (
                  <p className='text-muted-foreground text-sm'>
                    {t('No account actions have been triggered.')}
                  </p>
                )}
                {(data.actions ?? []).map((entry) => (
                  <article
                    key={entry.id}
                    className='space-y-1 rounded-lg border p-3 text-sm'
                  >
                    <p>
                      {entry.updated_at > 0 && (
                        <span className='text-muted-foreground me-2'>
                          {new Date(entry.updated_at * 1000).toLocaleString(
                            locale
                          )}
                        </span>
                      )}
                      {statusLabel(entry.kind, t)} ·{' '}
                      {statusLabel(
                        entry.status === 'unknown'
                          ? 'action_unknown'
                          : entry.status,
                        t
                      )}
                    </p>
                    {entry.error && (
                      <p className='text-muted-foreground'>
                        {statusLabel(entry.error, t)}
                      </p>
                    )}
                  </article>
                ))}
                {(data.actions ?? []).some(
                  (entry) =>
                    entry.kind === 'disable_account' &&
                    entry.status !== 'skipped'
                ) && (
                  <p className='text-muted-foreground text-sm'>
                    {t(
                      'Correcting a verdict cancels pending account actions. Emails already sent cannot be recalled; restore disabled accounts manually in user management.'
                    )}
                  </p>
                )}
              </section>
            </TabsContent>
          </Tabs>
          <ConfirmDialog
            open={Boolean(action)}
            onOpenChange={(open) => {
              if (!open) setAction('')
            }}
            title={actionTitle}
            confirmText={actionConfirm}
            destructive={action === 'violation'}
            desc={t(
              'Human decisions are preserved when a record is reviewed again. Correcting a false positive revokes only related automatic restrictions.'
            )}
            isLoading={review.isPending || requeue.isPending}
            handleConfirm={() => {
              if (action === 'requeue') {
                requeue.mutate({}, { onSuccess: () => setAction('') })
              } else {
                review.mutate(
                  { verdict: action, note },
                  { onSuccess: () => setAction('') }
                )
              }
            }}
          >
            {action !== 'requeue' && (
              <div className='space-y-2'>
                <Label htmlFor='review-note'>{t('Note')}</Label>
                <Textarea
                  id='review-note'
                  value={note}
                  onChange={(e) => setNote(e.target.value)}
                  maxLength={2000}
                />
              </div>
            )}
          </ConfirmDialog>
          {restriction && (
            <RestrictionEditor
              restriction={restriction}
              onClose={() => setRestriction(null)}
            />
          )}
        </div>
      )}
    </Dialog>
  )
}
