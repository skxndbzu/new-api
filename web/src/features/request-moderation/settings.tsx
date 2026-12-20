import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, Plus, ShieldCheck, SlidersHorizontal } from 'lucide-react'
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { SettingsCard } from '@/features/system-settings/components/settings-card'

import { moderationGet, moderationKey, useModerationMutation } from './api'
import { PolicyEditor } from './policy-editor'
import { configSchema } from './schema'
import type { ChannelOption, ModerationConfig, Policy, Settings } from './types'

export function ModerationSettings() {
  const { t } = useTranslation()
  const [testMode, setTestMode] = useState(false)
  const [editing, setEditing] = useState<Policy | null>(null)
  const settings = useQuery({
    queryKey: [...moderationKey, 'settings'],
    queryFn: () => moderationGet<Settings>('/settings'),
  })
  const channels = useQuery({
    queryKey: [...moderationKey, 'channels'],
    queryFn: () => moderationGet<ChannelOption[]>('/channels'),
  })
  if (settings.isPending || channels.isPending) return <LoadingState />
  if (settings.isError || channels.isError) {
    return (
      <ErrorState
        onRetry={() => {
          settings.refetch()
          channels.refetch()
        }}
      />
    )
  }
  const addPolicy = (
    <Button
      onClick={() => {
        setTestMode(false)
        setEditing(settings.data.default_policy)
      }}
    >
      <Plus className='size-4' />
      {t('Add policy')}
    </Button>
  )
  const channelMap = new Map(
    channels.data.map((channel) => [channel.id, channel])
  )
  const stale = settings.data.policies.filter(
    (policy) =>
      policy.enabled &&
      policy.channels.some((id) => channelMap.get(id)?.status !== 1)
  )
  if (editing) {
    return (
      <PolicyEditor
        policy={editing}
        channels={channels.data}
        initialTest={testMode}
        onClose={() => setEditing(null)}
      />
    )
  }
  return (
    <Tabs defaultValue='policies' className='gap-4 lg:flex-row'>
      <TabsList className='self-start lg:h-auto lg:w-44 lg:shrink-0 lg:flex-col lg:items-stretch'>
        <TabsTrigger value='policies'>{t('Moderation policies')}</TabsTrigger>
        <TabsTrigger value='global'>{t('Moderation settings')}</TabsTrigger>
      </TabsList>
      <TabsContent value='policies' className='min-w-0 space-y-4'>
        {stale.length > 0 && (
          <Alert className='border-warning/35 bg-warning/10'>
            <ShieldCheck />
            <AlertTitle>
              {t('Policies reference stopped or missing channels')}
            </AlertTitle>
            <AlertDescription>
              {stale.map((policy) => policy.name).join(' · ')}
            </AlertDescription>
          </Alert>
        )}
        <Card className='shadow-none'>
          <CardHeader className='flex flex-wrap items-center justify-between gap-3'>
            <div className='space-y-1'>
              <CardTitle>{t('Moderation policies')}</CardTitle>
              <CardDescription>
                {t(
                  'Choose which requests to review, which model to use, and when a person should intervene.'
                )}
              </CardDescription>
            </div>
            {settings.data.policies.length > 0 && addPolicy}
          </CardHeader>
          <CardContent>
            {!settings.data.policies.length ? (
              <EmptyState
                icon={ShieldCheck}
                title={t('Create your first moderation policy')}
                action={addPolicy}
                className='min-h-56'
              />
            ) : (
              <StaticDataTable<Policy>
                data={settings.data.policies}
                getRowKey={(policy) => policy.id}
                columns={[
                  {
                    id: 'name',
                    header: t('Name'),
                    cell: (p) => (
                      <div>
                        <div className='font-medium'>{p.name}</div>
                        <span className='text-muted-foreground text-xs'>
                          v{p.version}
                        </span>
                      </div>
                    ),
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (p) => (
                      <Badge variant={p.enabled ? 'secondary' : 'outline'}>
                        {p.enabled ? t('Enabled') : t('Disabled')}
                      </Badge>
                    ),
                  },
                  {
                    id: 'scope',
                    header: t('Coverage'),
                    cell: (p) => (
                      <div className='max-w-52 space-y-1 whitespace-normal'>
                        {p.channels.map((id) => (
                          <Badge
                            key={id}
                            variant={
                              channelMap.get(id)?.status === 1
                                ? 'outline'
                                : 'warning'
                            }
                            className='mr-1 mb-1'
                          >
                            #{id}{' '}
                            {channelMap.get(id)?.name ?? t('Channel missing')}
                          </Badge>
                        ))}
                        <div className='text-muted-foreground text-xs'>
                          {p.models?.length
                            ? p.models.join(', ')
                            : t('All models')}
                        </div>
                      </div>
                    ),
                  },
                  {
                    id: 'selection',
                    header: t('Selection rules'),
                    cell: (p) => (
                      <div className='space-y-1'>
                        {!!p.keywords?.length && (
                          <div>{t('Keyword matches')}</div>
                        )}
                        <div className='text-muted-foreground text-xs'>
                          {t('Unmatched sampling (%)')} {p.sample_percent}%
                        </div>
                        {!!p.user_review_interval_hours && (
                          <div className='text-muted-foreground text-xs'>
                            {t('Review interval (hours)')} ·{' '}
                            {p.user_review_interval_hours}
                          </div>
                        )}
                      </div>
                    ),
                  },
                  {
                    id: 'target',
                    header: t('Primary review channel'),
                    cell: (p) => (
                      <div>
                        #{p.primary.channel_id} · {p.primary.model}
                        <div className='text-muted-foreground text-xs'>
                          {p.primary.protocol === 'responses'
                            ? 'Responses'
                            : 'Chat Completions'}
                        </div>
                      </div>
                    ),
                  },
                  {
                    id: 'actions',
                    header: t('Violation actions'),
                    cell: (p) => (
                      <div className='flex max-w-42 flex-wrap gap-1'>
                        {p.auto_restrict && (
                          <Badge variant='warning'>
                            {t('Automatic restrictions')}
                          </Badge>
                        )}
                        {p.email_warning && (
                          <Badge variant='outline'>
                            {t('Send warning email')}
                          </Badge>
                        )}
                        {p.disable_account && (
                          <Badge variant='warning'>
                            {t('Disable user account')}
                          </Badge>
                        )}
                        {!p.auto_restrict &&
                          !p.email_warning &&
                          !p.disable_account && (
                            <Badge variant='outline'>{t('Record only')}</Badge>
                          )}
                      </div>
                    ),
                  },
                  {
                    id: 'edit',
                    header: t('Actions'),
                    cell: (p) => (
                      <div className='flex items-center'>
                        <Button
                          variant='ghost'
                          size='sm'
                          onClick={() => {
                            setTestMode(false)
                            setEditing(p)
                          }}
                        >
                          {t('Edit')}
                        </Button>
                        <Button
                          variant='ghost'
                          size='sm'
                          onClick={() => {
                            setTestMode(true)
                            setEditing(p)
                          }}
                        >
                          {t('Test')}
                        </Button>
                      </div>
                    ),
                  },
                ]}
              />
            )}
          </CardContent>
        </Card>
      </TabsContent>
      <TabsContent value='global' className='min-w-0'>
        <ConfigForm
          config={settings.data.config}
          defaults={settings.data.default_config}
        />
      </TabsContent>
    </Tabs>
  )
}

function ConfigForm(props: {
  config: ModerationConfig
  defaults?: ModerationConfig
}) {
  const { t } = useTranslation()
  const [advanced, setAdvanced] = useState(false)
  const form = useForm<ModerationConfig>({
    resolver: zodResolver(configSchema),
    values: props.config,
  })
  const save = useModerationMutation<ModerationConfig>('/settings', 'put')
  const groups: {
    title: string
    fields: [Exclude<keyof ModerationConfig, 'enabled'>, string][]
  }[] = [
    {
      title: t('Capacity and call budget'),
      fields: [
        ['workers', t('Workers per instance')],
        ['global_concurrency', t('Global model concurrency')],
        ['daily_calls', t('Daily model call budget')],
        ['max_pending_tasks', t('Global pending task limit')],
        ['max_stored_bytes', t('Review storage limit (GiB)')],
      ],
    },
    {
      title: t('Data retention'),
      fields: [
        ['pending_hours', t('Pending retention (hours)')],
        ['body_hours', t('Body retention (hours)')],
        ['evidence_hours', t('Violation evidence retention (hours)')],
        ['record_days', t('Record retention (days)')],
      ],
    },
    {
      title: t('Queue and request limits'),
      fields: [
        ['queue_tasks', t('Queue tasks per instance')],
        ['queue_bytes', t('Queue memory (MiB)')],
        ['max_body_bytes', t('Maximum request size (MiB)')],
        ['scan_bytes', t('Scan limit (MiB)')],
        ['review_bytes', t('Review input limit (MiB)')],
      ],
    },
  ]
  const renderGroup = (group: (typeof groups)[number]) => (
    <fieldset key={group.title} className='space-y-3'>
      <legend className='mb-3 text-sm font-semibold'>{group.title}</legend>
      <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-3'>
        {group.fields.map(([key, label]) => {
          let scale = 1
          if (key === 'max_stored_bytes') scale = 1024 ** 3
          else if (key.endsWith('_bytes')) scale = 1024 ** 2
          return (
            <Controller
              key={key}
              control={form.control}
              name={key}
              render={({ field }) => (
                <div className='space-y-2'>
                  <Label htmlFor={`moderation-${key}`}>{label}</Label>
                  <Input
                    id={`moderation-${key}`}
                    type='number'
                    min={0}
                    step={scale === 1 ? 1 : 'any'}
                    value={
                      Number.isFinite(field.value) ? field.value / scale : ''
                    }
                    onBlur={field.onBlur}
                    onChange={(event) =>
                      field.onChange(
                        event.target.value === ''
                          ? Number.NaN
                          : Math.round(Number(event.target.value) * scale)
                      )
                    }
                    aria-invalid={Boolean(form.formState.errors[key])}
                  />
                </div>
              )}
            />
          )
        })}
      </div>
    </fieldset>
  )
  return (
    <form
      className='space-y-4'
      onSubmit={form.handleSubmit(
        (value) =>
          save.mutate(
            { ...value, daily_tokens: props.config.daily_tokens },
            {
              onSuccess: () => toast.success(t('Saved successfully')),
            }
          ),
        () => setAdvanced(true)
      )}
    >
      <SettingsCard
        title={t('Moderation settings')}
        description={t(
          'Disabling monitoring pauses model calls and preserves existing restrictions.'
        )}
        className='shadow-none'
      >
        <Controller
          control={form.control}
          name='enabled'
          render={({ field }) => (
            <div className='flex items-center justify-between gap-4 rounded-lg border p-4'>
              <Label htmlFor='moderation-enabled'>
                {t('Enable request moderation')}
              </Label>
              <Switch
                id='moderation-enabled'
                checked={field.value}
                onCheckedChange={field.onChange}
              />
            </div>
          )}
        />
      </SettingsCard>
      {groups.slice(0, 2).map((group) => (
        <Card key={group.title} className='shadow-none'>
          <CardContent>{renderGroup(group)}</CardContent>
        </Card>
      ))}
      <Collapsible
        open={advanced}
        onOpenChange={setAdvanced}
        className='rounded-xl border'
      >
        <CollapsibleTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              className='w-full justify-between rounded-xl px-4'
            />
          }
        >
          <span className='flex items-center gap-2'>
            <SlidersHorizontal className='size-4' />
            {t('Advanced settings')}
          </span>
          <ChevronDown className='size-4' />
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className='space-y-6 border-t p-4'>
            <p className='text-muted-foreground text-sm'>
              {t(
                'Byte limits are not token limits. Choose a review model with sufficient context and image/file support. Memory protection may pause review before these limits are reached.'
              )}
            </p>
            {props.defaults && (
              <Button
                type='button'
                variant='outline'
                onClick={() => {
                  if (props.defaults) {
                    form.reset({
                      ...props.defaults,
                      enabled: form.getValues('enabled'),
                      daily_tokens: props.config.daily_tokens,
                    })
                  }
                }}
              >
                {t('Restore defaults')}
              </Button>
            )}
            {renderGroup(groups[2])}
          </div>
        </CollapsibleContent>
      </Collapsible>
      {Object.keys(form.formState.errors).length > 0 && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Check the moderation limits and required fields.')}
        </p>
      )}
      <div className='flex justify-end'>
        <Button type='submit' disabled={save.isPending}>
          {t('Save')}
        </Button>
      </div>
    </form>
  )
}
