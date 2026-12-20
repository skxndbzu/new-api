import { useMutation, useQuery } from '@tanstack/react-query'
import { FlaskConical, Loader2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { moderationGet, moderationKey, useModerationPermission } from './api'
import { statusLabel } from './status'
import { ModerationStatusBadge } from './status-badge'
import type { Content, Detail, ModerationTask, Policy } from './types'

export function ModerationTest(props: { getPolicy: () => Policy }) {
  const { t } = useTranslation()
  const [body, setBody] = useState(
    '{"messages":[{"role":"user","content":"Explain defensive security testing"}]}'
  )
  const canViewBody = useModerationPermission('body')
  const test = useMutation({
    mutationFn: async (modelCall: boolean) => {
      const response = await api.post<{
        success: boolean
        data: {
          content: Content
          selection: string
          task: ModerationTask | null
        }
      }>('/api/request_moderation/test', {
        policy: props.getPolicy(),
        body,
        model_call: modelCall,
      })
      return requireServerSuccess(response.data).data
    },
  })
  const id = test.data?.task?.id
  const result = useQuery({
    queryKey: [...moderationKey, 'test', id],
    queryFn: () => moderationGet<Detail>(`/records/${id}`),
    enabled: Boolean(id) && canViewBody,
    refetchInterval: (query) =>
      ['completed', 'failed', 'expired'].includes(
        query.state.data?.task.status ?? ''
      ) || query.state.error
        ? false
        : 2000,
  })
  const waiting =
    Boolean(id) &&
    canViewBody &&
    !result.isError &&
    !['completed', 'failed', 'expired'].includes(result.data?.task.status ?? '')
  return (
    <section className='bg-muted/20 mt-5 space-y-4 rounded-xl border p-4'>
      <div className='flex items-center gap-2'>
        <FlaskConical className='text-primary size-4' />
        <h3 className='text-sm font-semibold'>{t('Test policy')}</h3>
        <Badge variant='outline'>{t('Test')}</Badge>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Model tests consume the shared review budget and never create restrictions.'
        )}
      </p>
      <div className='grid items-start gap-4 lg:grid-cols-2'>
        <div className='space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='moderation-test-body'>
              {t('Test request JSON')}
            </Label>
            <Textarea
              id='moderation-test-body'
              autoFocus
              value={body}
              onChange={(e) => setBody(e.target.value)}
              className='bg-background min-h-32 font-mono text-sm'
            />
          </div>
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              variant='outline'
              disabled={test.isPending || waiting}
              onClick={() => test.mutate(false)}
            >
              {t('Test selection rules')}
            </Button>
            <Button
              type='button'
              disabled={test.isPending || waiting}
              onClick={() => test.mutate(true)}
            >
              {(test.isPending || waiting) && (
                <Loader2 className='size-4 animate-spin' />
              )}
              {t('Test review model')}
            </Button>
          </div>
        </div>
        <div className='bg-background min-w-0 space-y-4 rounded-xl border p-4'>
          <h4 className='font-medium'>{t('Test result')}</h4>
          {!test.data && !test.isError && (
            <p className='text-muted-foreground text-sm'>
              {t('Run a test to see the result.')}
            </p>
          )}
          {test.isError && (
            <ErrorState
              className='min-h-28'
              onRetry={() => test.mutate(test.variables ?? false)}
            />
          )}
          {test.data && (
            <p className='text-sm'>
              {statusLabel(test.data.selection, t)} · {t('Keyword matches')}:{' '}
              {test.data.content.hits.join(', ') || '—'}
            </p>
          )}
          {waiting && (
            <p
              role='status'
              className='text-muted-foreground flex items-center gap-2 text-sm'
            >
              <Loader2 className='size-4 animate-spin' />
              {t('Queued for review')} #{id}
            </p>
          )}
          {result.isError && (
            <ErrorState className='min-h-28' onRetry={() => result.refetch()} />
          )}
          {result.data && (
            <div className='bg-background space-y-2 rounded-lg border p-3 text-sm'>
              <div className='flex gap-2'>
                <ModerationStatusBadge value={result.data.task.status} />
                <ModerationStatusBadge value={result.data.task.verdict} />
              </div>
              {result.data.task.error && (
                <p className='text-destructive'>
                  {statusLabel(result.data.task.error, t)}
                </p>
              )}
              {result.data.history.map((entry) => (
                <p key={entry.id}>{entry.detail?.reason}</p>
              ))}
            </div>
          )}
          {id && !canViewBody && (
            <p>
              {t('Queued for review')} #{id}
            </p>
          )}
        </div>
      </div>
    </section>
  )
}
