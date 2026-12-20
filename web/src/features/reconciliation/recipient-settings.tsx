import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

const path = '/api/reconciliation/settings'
const queryKey = ['reconciliation', 'settings']
type Response = { success: boolean; data: { recipient: string } }

export function RecipientSettings() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<string | null>(null)
  const settings = useQuery({
    queryKey,
    queryFn: async () =>
      requireServerSuccess((await api.get<Response>(path)).data).data,
  })
  const save = useMutation({
    mutationFn: async (recipient: string) =>
      requireServerSuccess((await api.put<Response>(path, { recipient })).data)
        .data,
    onSuccess: (data) => {
      client.setQueryData(queryKey, data)
      setDraft(null)
    },
  })
  if (settings.isPending) return <p>{t('Loading...')}</p>
  if (settings.isError)
    {return (
      <div role='alert'>
        {settings.error.message}
        <Button variant='link' onClick={() => void settings.refetch()}>
          {t('Retry')}
        </Button>
      </div>
    )}
  const address = draft ?? settings.data.recipient
  return (
    <form
      className='mb-4 grid max-w-md gap-2'
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(address.trim())
      }}
    >
      <Label htmlFor='reconciliation-recipient'>
        {t('Notification Email')}
      </Label>
      <div className='flex items-center gap-2'>
        <Input
          id='reconciliation-recipient'
          type='email'
          required
          maxLength={254}
          value={address}
          disabled={save.isPending}
          onChange={(e) => {
            setDraft(e.target.value)
            save.reset()
          }}
        />
        <Button
          type='submit'
          disabled={
            save.isPending ||
            !address.trim() ||
            address.trim() === settings.data.recipient
          }
        >
          {t('Save changes')}
        </Button>
      </div>
      {save.isError && <p role='alert'>{save.error.message}</p>}
      {save.isSuccess && <p role='status'>{t('Saved successfully')}</p>}
    </form>
  )
}
