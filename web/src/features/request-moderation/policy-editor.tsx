import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { UpstreamModelSelection } from '@/features/channels/components/upstream-model-selection'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { moderationKey } from './api'
import { policySchema, type PolicyForm } from './schema'
import { ModerationTest } from './test-panel'
import type { ChannelOption, Policy } from './types'

export function PolicyEditor(props: {
  policy: Policy
  channels: ChannelOption[]
  onClose: () => void
  initialTest?: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const isRoot = useAuthStore((s) => s.auth.user?.role === 100)
  const [showTest, setShowTest] = useState(Boolean(props.initialTest))
  const [step, setStep] = useState('scope')
  const [userCoverageEnabled, setUserCoverageEnabled] = useState(
    (props.policy.user_review_interval_hours ?? 0) > 0
  )
  const form = useForm<PolicyForm>({
    resolver: zodResolver(policySchema),
    defaultValues: {
      ...props.policy,
      primary: {
        ...props.policy.primary,
        protocol:
          props.policy.primary.protocol === 'responses' ? 'responses' : 'chat',
      },
      channels: props.policy.channels ?? [],
      models: props.policy.models ?? [],
      keywords: props.policy.keywords ?? [],
      user_review_interval_hours: props.policy.user_review_interval_hours ?? 0,
      email_warning: props.policy.email_warning ?? false,
      disable_account: props.policy.disable_account ?? false,
      actions_require_human: props.policy.actions_require_human ?? true,
      fallback: props.policy.fallback
        ? {
            ...props.policy.fallback,
            protocol:
              props.policy.fallback.protocol === 'responses'
                ? 'responses'
                : 'chat',
          }
        : null,
      subject: props.policy.subject === 'token' ? 'token' : 'user',
      min_severity: props.policy.min_severity as PolicyForm['min_severity'],
    },
  })
  const save = useMutation({
    mutationFn: async (submission: { policy: PolicyForm; proof?: string }) => {
      const config = submission.proof
        ? {
            headers: { 'X-Security-Proof': submission.proof },
            singleUseAuthorization: true as const,
          }
        : undefined
      const response = config
        ? await api.put(
            '/api/request_moderation/policies',
            submission.policy,
            config
          )
        : await api.put('/api/request_moderation/policies', submission.policy)
      return requireServerSuccess(response.data)
    },
    onSuccess: () => {
      client.invalidateQueries({ queryKey: moderationKey })
      props.onClose()
    },
  })
  const primary = form.watch('primary')
  const fallback = form.watch('fallback')
  const automatic = form.watch('auto_restrict')
  const emailWarning = form.watch('email_warning')
  const disableAccount = form.watch('disable_account')
  const hasActions = automatic || emailWarning || disableAccount
  const selectedChannels = form.watch('channels')
  const selectedModels = form.watch('models')
  const businessModels = useMemo(() => {
    const names = props.channels
      .filter((channel) => selectedChannels.includes(channel.id))
      .flatMap((channel) => channel.models.split(','))
    return [
      ...new Set(
        [...names, ...(props.policy.models ?? []), ...selectedModels]
          .map((name) => name.trim())
          .filter(Boolean)
      ),
    ].sort()
  }, [props.channels, props.policy.models, selectedChannels, selectedModels])
  const targets = [
    { key: 'primary', value: primary, label: t('Primary review channel') },
    { key: 'fallback', value: fallback, label: t('Fallback review channel') },
  ] as const
  const fields = [
    ['sample_percent', t('Unmatched sampling (%)'), 0, 100],
    ['timeout_seconds', t('Review timeout (seconds)'), 1, 600],
    ['retries', t('Maximum retries'), 0, 5],
  ] as const
  const editorTitle = props.policy.id ? t('Edit policy') : t('Add policy')
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div>
          <h2 className='text-lg font-semibold'>
            {showTest ? t('Test policy') : editorTitle}
          </h2>
          {props.policy.name && (
            <p className='text-muted-foreground text-sm'>{props.policy.name}</p>
          )}
        </div>
        <Button variant='outline' onClick={props.onClose}>
          {t('Back to policies')}
        </Button>
      </div>
      <div
        className={
          showTest
            ? 'hidden'
            : 'grid items-start gap-4 xl:grid-cols-[minmax(0,1.75fr)_minmax(0,1fr)]'
        }
      >
        <PanelWrapper
          title={
            <Tabs
              value={step}
              onValueChange={(value) => setStep(String(value))}
            >
              <TabsList className='h-auto flex-wrap'>
                <TabsTrigger value='scope'>
                  {t('Coverage and triggers')}
                </TabsTrigger>
                <TabsTrigger value='model'>
                  {t('Review model and criteria')}
                </TabsTrigger>
                <TabsTrigger value='actions'>
                  {t('Violation actions')}
                </TabsTrigger>
              </TabsList>
            </Tabs>
          }
          className='shadow-none'
        >
          <form
            id='moderation-policy-form'
            className='space-y-6'
            onSubmit={form.handleSubmit(
              async (value) => {
                let proof: string | undefined
                if (value.disable_account || props.policy.disable_account) {
                  try {
                    const result = await verification.requestVerification({
                      scope: 'admin.user.moderation',
                      context: { policy: value },
                      title: t('Verify account enforcement policy'),
                      description: t(
                        'Confirm your identity to save a policy that can disable user accounts.'
                      ),
                    })
                    if (!result) return
                    proof = result.proof_token
                  } catch (error) {
                    handleServerError(AuthOperationError.from(error))
                    return
                  }
                }
                save.mutate({ policy: value, proof })
              },
              (errors) => {
                if (
                  errors.name ||
                  errors.channels ||
                  errors.models ||
                  errors.keywords ||
                  errors.sample_percent ||
                  errors.user_review_interval_hours
                ) {
                  setStep('scope')
                } else if (
                  errors.rules ||
                  errors.primary ||
                  errors.fallback ||
                  errors.timeout_seconds ||
                  errors.retries
                ) {
                  setStep('model')
                } else setStep('actions')
              }
            )}
          >
            <div hidden={step !== 'scope'} className='space-y-4'>
              <div className='space-y-2'>
                <div className='flex flex-wrap items-center justify-between gap-3'>
                  <Label htmlFor='policy-name'>{t('Name')}</Label>
                  <Controller
                    control={form.control}
                    name='enabled'
                    render={({ field }) => (
                      <Label className='inline-flex items-center gap-2 text-sm font-normal'>
                        <Switch
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                        {field.value ? t('Enabled') : t('Disabled')}
                      </Label>
                    )}
                  />
                </div>
                <Input
                  id='policy-name'
                  {...form.register('name')}
                  maxLength={128}
                />
              </div>
              <fieldset className='space-y-3 rounded-xl border p-4'>
                <legend className='px-1 text-sm font-semibold'>
                  {t('Monitored business channels')}
                </legend>
                <Label htmlFor='policy-channels'>{t('Channels')}</Label>
                <MultiSelect
                  id='policy-channels'
                  options={props.channels.map((channel) => ({
                    value: String(channel.id),
                    label: `${channel.name} (#${channel.id})`,
                  }))}
                  selected={selectedChannels.map(String)}
                  onChange={(values) =>
                    form.setValue('channels', values.map(Number), {
                      shouldValidate: true,
                      shouldDirty: true,
                    })
                  }
                  maxVisibleChips={6}
                />
              </fieldset>
              <section className='space-y-3 rounded-xl border p-4'>
                <h3 className='text-sm font-semibold'>
                  {t('Selection rules')}
                </h3>
                <h4 className='text-sm font-medium'>{t('Business models')}</h4>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Choose models from the monitored channels. Leave all unchecked to review all models.'
                  )}
                </p>
                <Controller
                  control={form.control}
                  name='models'
                  render={({ field }) => (
                    <UpstreamModelSelection
                      models={businessModels}
                      existingModels={businessModels}
                      selected={field.value}
                      onChange={field.onChange}
                      showChanges={false}
                      summaryText={t('Models configured on monitored channels')}
                    />
                  )}
                />
                <div className='bg-muted/30 space-y-3 rounded-lg p-3'>
                  <Label className='inline-flex items-center gap-2'>
                    <Switch
                      checked={userCoverageEnabled}
                      onCheckedChange={(enabled) => {
                        setUserCoverageEnabled(enabled)
                        form.setValue(
                          'user_review_interval_hours',
                          enabled ? 24 : 0,
                          { shouldDirty: true, shouldValidate: true }
                        )
                      }}
                    />
                    {t('Per-user review coverage')}
                  </Label>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Review each active user within this policy at least once per interval. Pending reviews are not duplicated; failed reviews can be retried by later requests after a short cooldown. Queue and budget limits still apply.'
                    )}
                  </p>
                  {userCoverageEnabled && (
                    <div className='flex flex-wrap items-center gap-3'>
                      <Label htmlFor='user-review-interval'>
                        {t('Review interval (hours)')}
                      </Label>
                      <Input
                        id='user-review-interval'
                        className='w-24'
                        type='number'
                        min={1}
                        max={720}
                        {...form.register('user_review_interval_hours', {
                          valueAsNumber: true,
                        })}
                      />
                    </div>
                  )}
                </div>
                <Label htmlFor='policy-keywords'>
                  {t('Keywords (one per line)')}
                </Label>
                <Controller
                  control={form.control}
                  name='keywords'
                  render={({ field }) => (
                    <Textarea
                      id='policy-keywords'
                      value={field.value.join('\n')}
                      onChange={(e) =>
                        field.onChange(e.target.value.split('\n'))
                      }
                      className='min-h-28'
                    />
                  )}
                />
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Keyword matches always enter review. Other requests use sampling and per-user coverage. A keyword match is not a violation.'
                  )}
                </p>
                <div className='grid gap-4 sm:grid-cols-3'>
                  {fields.slice(0, 1).map(([name, label, min, max]) => (
                    <div key={name} className='space-y-2'>
                      <Label htmlFor={name}>{label}</Label>
                      <Input
                        id={name}
                        type='number'
                        min={min}
                        max={max}
                        step={name === 'sample_percent' ? '0.01' : '1'}
                        {...form.register(name, { valueAsNumber: true })}
                      />
                    </div>
                  ))}
                </div>
              </section>
            </div>
            <div hidden={step !== 'model'} className='space-y-3'>
              <section className='space-y-3 rounded-xl border p-4'>
                <h3 className='text-sm font-semibold'>
                  {t('Review model and criteria')}
                </h3>
                <Label htmlFor='policy-rules'>{t('Review criteria')}</Label>
                <Textarea
                  id='policy-rules'
                  className='min-h-32'
                  {...form.register('rules')}
                  maxLength={16000}
                />
                <Label className='flex items-center gap-2'>
                  <Checkbox
                    checked={Boolean(fallback)}
                    onCheckedChange={(enabled) =>
                      form.setValue(
                        'fallback',
                        enabled
                          ? {
                              channel_id: 0,
                              model: '',
                              protocol: primary.protocol,
                            }
                          : null
                      )
                    }
                  />
                  {t('Enable fallback review channel')}
                </Label>
                {targets.map(
                  (target) =>
                    target.value && (
                      <fieldset
                        key={target.key}
                        className='grid gap-3 rounded-lg border p-3 sm:grid-cols-2'
                      >
                        <legend>{target.label}</legend>
                        <div className='space-y-2'>
                          <Label htmlFor={`${target.key}-channel`}>
                            {t('Channel')}
                          </Label>
                          <NativeSelect
                            id={`${target.key}-channel`}
                            className='w-full'
                            value={target.value.channel_id}
                            onChange={(e) =>
                              form.setValue(target.key, {
                                channel_id: Number(e.target.value),
                                model: '',
                                protocol: target.value?.protocol ?? 'responses',
                              })
                            }
                          >
                            <NativeSelectOption value={0}>
                              {t('Select channel')}
                            </NativeSelectOption>
                            {props.channels
                              .filter(
                                (channel) =>
                                  channel.review_supported &&
                                  channel.status === 1
                              )
                              .map((channel) => (
                                <NativeSelectOption
                                  key={channel.id}
                                  value={channel.id}
                                >
                                  {channel.name} (#{channel.id})
                                </NativeSelectOption>
                              ))}
                          </NativeSelect>
                        </div>
                        <div className='space-y-2'>
                          <Label htmlFor={`${target.key}-model`}>
                            {t('Model')}
                          </Label>
                          <NativeSelect
                            id={`${target.key}-model`}
                            className='w-full'
                            value={target.value.model}
                            onChange={(e) =>
                              form.setValue(
                                `${target.key}.model`,
                                e.target.value
                              )
                            }
                          >
                            <NativeSelectOption value=''>
                              {t('Select model')}
                            </NativeSelectOption>
                            {(
                              props.channels.find(
                                (channel) =>
                                  channel.id === target.value?.channel_id
                              )?.models ?? ''
                            )
                              .split(',')
                              .filter(Boolean)
                              .map((model) => (
                                <NativeSelectOption key={model} value={model}>
                                  {model}
                                </NativeSelectOption>
                              ))}
                          </NativeSelect>
                        </div>
                        <div className='space-y-2 sm:col-span-2'>
                          <Label htmlFor={`${target.key}-protocol`}>
                            {t('Review protocol')}
                          </Label>
                          <NativeSelect
                            id={`${target.key}-protocol`}
                            value={target.value.protocol}
                            onChange={(event) =>
                              form.setValue(
                                `${target.key}.protocol`,
                                event.target.value === 'responses'
                                  ? 'responses'
                                  : 'chat'
                              )
                            }
                          >
                            <NativeSelectOption value='responses'>
                              Responses
                            </NativeSelectOption>
                            <NativeSelectOption value='chat'>
                              Chat Completions
                            </NativeSelectOption>
                          </NativeSelect>
                          <p className='text-muted-foreground text-sm'>
                            {t(
                              'Use Responses on an OpenAI-compatible channel for documents and spreadsheets. Chat Completions supports images and inline PDF files. The review model must support these inputs.'
                            )}
                          </p>
                        </div>
                      </fieldset>
                    )
                )}
              </section>
              <div className='grid gap-3 sm:grid-cols-2'>
                {fields.slice(1).map(([name, label, min, max]) => (
                  <div className='space-y-2' key={name}>
                    <Label htmlFor={name}>{label}</Label>
                    <Input
                      id={name}
                      type='number'
                      min={min}
                      max={max}
                      {...form.register(name, { valueAsNumber: true })}
                    />
                  </div>
                ))}
              </div>
            </div>
            <div hidden={step !== 'actions'}>
              <section className='space-y-3 rounded-xl border p-4'>
                <div className='flex flex-wrap items-center gap-2'>
                  <h3 className='text-sm font-semibold'>
                    {t('Violation actions')}
                  </h3>
                  <Badge variant={hasActions ? 'warning' : 'outline'}>
                    {hasActions ? t('Actions configured') : t('Record only')}
                  </Badge>
                </div>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Start with records and human review. Enable automatic restrictions only after validating your policy.'
                  )}
                </p>
                <div className='grid gap-3 sm:grid-cols-3'>
                  <Controller
                    control={form.control}
                    name='auto_restrict'
                    render={({ field }) => (
                      <Label className='flex items-center gap-2 rounded-lg border p-3'>
                        <Switch
                          checked={field.value}
                          onCheckedChange={field.onChange}
                        />
                        {t('Automatic restrictions')}
                      </Label>
                    )}
                  />
                  {(
                    [
                      ['email_warning', t('Send warning email')],
                      ['disable_account', t('Disable user account')],
                    ] as const
                  ).map(([name, label]) => (
                    <Controller
                      key={name}
                      control={form.control}
                      name={name}
                      render={({ field }) => (
                        <Label className='flex items-center gap-2 rounded-lg border p-3'>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                            disabled={name === 'disable_account' && !isRoot}
                          />
                          {label}
                        </Label>
                      )}
                    />
                  ))}
                </div>
                {(emailWarning || disableAccount) && (
                  <div className='bg-muted/30 space-y-3 rounded-lg p-3'>
                    <Controller
                      control={form.control}
                      name='actions_require_human'
                      render={({ field }) => (
                        <Label className='flex items-center gap-2'>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                          {t('Require human confirmation for account actions')}
                        </Label>
                      )}
                    />
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'When enabled, warning emails and account suspension wait for a human to confirm the violation. When disabled, complete machine violations at the minimum severity can trigger them.'
                      )}
                    </p>
                    {emailWarning && (
                      <p className='text-muted-foreground text-xs'>
                        {t(
                          'Send to the bound email after a qualifying violation, at most once per user and policy every 24 hours. Requires SMTP. Request content is not included.'
                        )}
                      </p>
                    )}
                    {disableAccount && (
                      <p className='text-destructive text-xs'>
                        {t(
                          'Suspend the whole account after the violation threshold is reached. Administrator accounts are excluded. Only a super administrator can configure this action. Restore accounts manually in user management.'
                        )}
                      </p>
                    )}
                  </div>
                )}
                {hasActions && (
                  <div className='grid gap-4 rounded-lg border p-3 sm:grid-cols-2'>
                    {automatic && (
                      <div>
                        <Label htmlFor='policy-subject'>
                          {t('Restriction subject')}
                        </Label>
                        <NativeSelect
                          id='policy-subject'
                          {...form.register('subject')}
                        >
                          <NativeSelectOption value='user'>
                            {t('User')}
                          </NativeSelectOption>
                          <NativeSelectOption value='token'>
                            {t('Token')}
                          </NativeSelectOption>
                        </NativeSelect>
                      </div>
                    )}
                    <div>
                      <Label htmlFor='policy-severity'>
                        {t('Minimum severity')}
                      </Label>
                      <NativeSelect
                        id='policy-severity'
                        {...form.register('min_severity')}
                      >
                        <NativeSelectOption value='low'>
                          {t('Low')}
                        </NativeSelectOption>
                        <NativeSelectOption value='medium'>
                          {t('Medium')}
                        </NativeSelectOption>
                        <NativeSelectOption value='high'>
                          {t('High')}
                        </NativeSelectOption>
                      </NativeSelect>
                    </div>
                    {(
                      [
                        ['window_hours', t('Violation window (hours)')],
                        ['violation_count', t('Distinct violating requests')],
                        [
                          'restriction_hours',
                          t('Restriction duration (hours)'),
                        ],
                      ] as const
                    )
                      .filter(([name]) =>
                        name === 'restriction_hours'
                          ? automatic
                          : automatic || disableAccount
                      )
                      .map(([name, label]) => (
                        <div key={name}>
                          <Label htmlFor={name}>{label}</Label>
                          <Input
                            id={name}
                            type='number'
                            min={1}
                            {...form.register(name, { valueAsNumber: true })}
                          />
                        </div>
                      ))}
                    <p className='text-muted-foreground text-sm sm:col-span-2'>
                      {t(
                        'Only complete, validated violations can trigger automatic restrictions.'
                      )}
                    </p>
                  </div>
                )}
              </section>
            </div>
            {Object.keys(form.formState.errors).length > 0 && (
              <p role='alert' className='text-destructive'>
                {t('Check the moderation limits and required fields.')}
              </p>
            )}
            <div className='flex flex-wrap justify-end gap-2 border-t pt-4'>
              <Button type='button' variant='ghost' onClick={props.onClose}>
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                variant='outline'
                onClick={() => setShowTest(true)}
              >
                {t('Test policy')}
              </Button>
              <Button
                type='submit'
                disabled={
                  save.isPending ||
                  verification.isActive ||
                  (!isRoot && Boolean(props.policy.disable_account))
                }
              >
                {t('Save')}
              </Button>
            </div>
          </form>
        </PanelWrapper>
        <PanelWrapper title={t('Policy summary')} className='shadow-none'>
          <dl className='divide-y text-sm'>
            {[
              [t('Name'), form.watch('name') || '—'],
              [
                t('Status'),
                form.watch('enabled') ? t('Enabled') : t('Disabled'),
              ],
              [
                t('Monitored business channels'),
                selectedChannels.map((id) => `#${id}`).join(', ') || '—',
              ],
              [
                t('Business models'),
                selectedModels.length
                  ? selectedModels.join(', ')
                  : t('All models'),
              ],
              [
                t('Primary review channel'),
                primary.channel_id
                  ? `#${primary.channel_id} · ${primary.model}`
                  : '—',
              ],
              [
                t('Fallback review channel'),
                fallback?.channel_id
                  ? `#${fallback.channel_id} · ${fallback.model}`
                  : '—',
              ],
              [
                t('Violation actions'),
                hasActions ? t('Actions configured') : t('Record only'),
              ],
            ].map(([label, value]) => (
              <div className='flex justify-between gap-3 py-2.5' key={label}>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='min-w-0 text-end font-medium break-words'>
                  {value}
                </dd>
              </div>
            ))}
          </dl>
        </PanelWrapper>
      </div>
      {showTest && (
        <div className='flex flex-col items-stretch space-y-3'>
          <Button
            variant='outline'
            className='self-start'
            onClick={() => setShowTest(false)}
          >
            {t('Back to policy editor')}
          </Button>
          <ModerationTest getPolicy={form.getValues} />
        </div>
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
