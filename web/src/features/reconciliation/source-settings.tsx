import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type Source = { account: string; mode: string; channel_id: number }
const path = '/api/reconciliation/sources'
const key = ['reconciliation', 'sources']
const initial: Source = { account: '', mode: 'manual', channel_id: 0 }

export function SourceSettings() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [selection, setSelection] = useState('')
  const [draft, setDraft] = useState<Source>(initial)
  const sources = useQuery({
    queryKey: key,
    queryFn: async () =>
      requireServerSuccess(
        (await api.get<{ success: boolean; data: Source[] }>(path)).data
      ).data,
    enabled: open,
  })
  const save = useMutation({
    mutationFn: async (source: Source) =>
      requireServerSuccess(
        (await api.post<{ success: boolean; data: Source }>(path, source)).data
      ).data,
    onSuccess: async (source) => {
      client.setQueryData<Source[]>(key, (old) => [
        ...(old ?? []).filter((item) => item.account !== source.account),
        source,
      ])
      setSelection(source.account)
      setDraft(source)
      await client.invalidateQueries({ queryKey: ['reconciliation'] })
    },
  })
  const selected = sources.data?.find((item) => item.account === selection)
  const unchanged =
    selected?.mode === draft.mode &&
    (draft.mode === 'manual' || selected.channel_id === draft.channel_id)
  return (
    <div className='mb-4'>
      <Button
        variant='outline'
        size='sm'
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {t('Configure')} · {t('Source')}
      </Button>
      {open && (
        <div className='mt-3'>
          {sources.isPending && <p>{t('Loading...')}</p>}
          {sources.isError && (
            <p role='alert'>
              {sources.error.message}{' '}
              <Button variant='link' onClick={() => void sources.refetch()}>
                {t('Retry')}
              </Button>
            </p>
          )}
          {sources.data && (
            <form
              onSubmit={(event) => {
                event.preventDefault()
                save.mutate({
                  ...draft,
                  account: draft.account.trim(),
                  channel_id: draft.mode === 'manual' ? 0 : draft.channel_id,
                })
              }}
            >
              <fieldset
                disabled={save.isPending}
                className='grid max-w-xl gap-2'
              >
                <Label htmlFor='recon-source-list'>{t('Account')}</Label>
                <NativeSelect
                  id='recon-source-list'
                  value={selection}
                  onChange={(event) => {
                    const account = event.target.value
                    setSelection(account)
                    setDraft(
                      sources.data.find((s) => s.account === account) ?? initial
                    )
                    save.reset()
                  }}
                >
                  <NativeSelectOption value=''>{t('Add')}</NativeSelectOption>
                  {sources.data.map((s) => (
                    <NativeSelectOption key={s.account} value={s.account}>
                      {s.account}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                {!selection && (
                  <>
                    <Label htmlFor='recon-account-name'>{t('Name')}</Label>
                    <Input
                      id='recon-account-name'
                      required
                      maxLength={96}
                      value={draft.account}
                      onChange={(e) => {
                        setDraft({ ...draft, account: e.target.value })
                        save.reset()
                      }}
                    />
                  </>
                )}
                <Label htmlFor='recon-source-mode'>{t('Mode')}</Label>
                <NativeSelect
                  id='recon-source-mode'
                  value={draft.mode}
                  onChange={(e) => {
                    setDraft({ ...draft, mode: e.target.value })
                    save.reset()
                  }}
                >
                  <NativeSelectOption value='manual'>
                    {t('Manual')}
                  </NativeSelectOption>
                  <NativeSelectOption value='newapi_wallet'>
                    New API · {t('Wallet')} · {t('Balance')}
                  </NativeSelectOption>
                  <NativeSelectOption value='newapi_key_usage'>
                    New API · API Key · {t('Cumulative usage')}
                  </NativeSelectOption>
                  <NativeSelectOption value='sub2api_wallet'>
                    Sub2API · {t('Wallet')} · USD
                  </NativeSelectOption>
                </NativeSelect>
                {draft.mode !== 'manual' && (
                  <>
                    <Label htmlFor='recon-source-channel'>
                      {t('Channel ID')}
                    </Label>
                    <Input
                      id='recon-source-channel'
                      required
                      type='number'
                      min={1}
                      step={1}
                      value={draft.channel_id || ''}
                      onChange={(e) => {
                        setDraft({
                          ...draft,
                          channel_id: Number(e.target.value),
                        })
                        save.reset()
                      }}
                    />
                  </>
                )}
                <Button
                  type='submit'
                  className='w-fit'
                  disabled={
                    unchanged ||
                    !draft.account.trim() ||
                    (!selection &&
                      sources.data.some(
                        (s) => s.account === draft.account.trim()
                      ))
                  }
                >
                  {t('Save changes')}
                </Button>
                {save.isError && <p role='alert'>{save.error.message}</p>}
                {save.isSuccess && (
                  <p role='status'>{t('Saved successfully')}</p>
                )}
              </fieldset>
            </form>
          )}
        </div>
      )}
    </div>
  )
}
