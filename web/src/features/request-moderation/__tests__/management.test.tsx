import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ModerationOverview } from '../overview'
import { PolicyEditor } from '../policy-editor'
import { ModerationDetail } from '../record-detail'
import { ModerationRecords } from '../records'
import { RestrictionEditor } from '../restriction-editor'
import { ModerationSettings } from '../settings'
import { ModerationTest } from '../test-panel'
import type { ModerationConfig, Policy } from '../types'
import { ModerationWarningEmails } from '../warning-emails'

const clients: QueryClient[] = []

it('opens the violation view with reviewed violations included', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0, page: 1, size: 20 } },
  })
  renderManagement(<ModerationRecords initialView='violations' />)
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        view: 'violations',
        review_only: false,
        page: 1,
        size: 20,
      }),
    })
  )
  expect(screen.getByRole('button', { name: /^All$/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

it('warns when stored moderation bodies nearly exhaust capacity', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        available: true,
        healthy: true,
        config: { enabled: true, max_stored_bytes: 1000 },
        stored_bytes: 999,
        upstream_blocked: 3,
        counters: [],
        local_counters: {},
        statuses: [],
        verdicts: [],
        queue_tasks: 0,
        queue_bytes: 0,
        oldest_pending: 0,
        cost_usd: null,
        budget: { calls: 0, tokens: 0, unknown_calls: 0, reserved_tokens: 0 },
      },
    },
  })
  renderManagement(<ModerationOverview />)
  expect(
    await screen.findByText('Moderation storage is almost full')
  ).toBeVisible()
  expect(
    screen.getByText(
      'New review bodies may be dropped. Check retention and storage capacity; upstream block metadata is still recorded.'
    )
  ).toBeVisible()
})

it('filters final failures and upstream blocks without hiding reviewed records', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0, page: 1, size: 20 } },
  })
  renderManagement(<ModerationRecords />)
  await user.click(screen.getByRole('button', { name: 'Final failures' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        status: 'failed',
        review_only: false,
        test: 'exclude',
        page: 1,
        size: 20,
      }),
    })
  )
  await user.click(
    screen.getByRole('button', { name: 'Upstream safety blocks' })
  )
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        view: 'upstream_blocked',
        status: '',
        review_only: false,
      }),
    })
  )
  expect(
    screen.getByText(
      'An upstream block is a signal for review, not a confirmed violation.'
    )
  ).toBeVisible()
})
const verification = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: verification.request,
    isActive: false,
    dialogProps: {},
  }),
  SecureVerificationDialog: () => null,
}))
const policy: Policy = {
  id: 3,
  version: 2,
  name: 'Text review',
  enabled: true,
  channels: [7],
  models: [],
  keywords: ['attack'],
  sample_percent: 1,
  rules: 'Allow authorized testing',
  primary: { channel_id: 9, model: 'review-a', protocol: 'chat' },
  fallback: null,
  timeout_seconds: 30,
  retries: 2,
  auto_restrict: false,
  subject: 'user',
  window_hours: 24,
  violation_count: 3,
  min_severity: 'high',
  restriction_hours: 24,
}

beforeEach(() => {
  verification.request.mockReset()
  localStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})

it('shows warning recipients and filters delivery outcomes without sending emails', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 1,
            task_id: 31,
            user_id: 42,
            status: 'succeeded',
            error: '',
            created_at: 1700000000,
            updated_at: 1700000300,
          },
        ],
        total: 1,
        page: 1,
        size: 20,
        usernames: { '42': 'alice' },
      },
    },
  })
  const post = vi.spyOn(api, 'post')
  renderManagement(<ModerationWarningEmails />)
  expect(await screen.findByText('alice')).toBeVisible()
  expect(screen.getByText('User ID: 42')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Source record #31' })
  ).toBeEnabled()
  expect(get).toHaveBeenLastCalledWith(
    '/api/request_moderation/warning_emails',
    {
      params: { status: 'succeeded', user_id: '', page: 1, size: 20 },
    }
  )
  await user.type(screen.getByLabelText('User ID'), '42')
  expect(get).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/request_moderation/warning_emails',
      {
        params: { status: 'succeeded', user_id: '42', page: 1, size: 20 },
      }
    )
  )
  get.mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 2,
            task_id: 32,
            user_id: 42,
            status: 'failed',
            error: 'mail_delivery_failed',
            created_at: 1700000000,
            updated_at: 1700000300,
          },
        ],
        total: 1,
        page: 1,
        size: 20,
        usernames: {},
      },
    },
  })
  await user.selectOptions(screen.getByLabelText('Status'), 'failed')
  await user.click(
    await screen.findByRole('button', { name: 'Delivery details' })
  )
  expect(
    await screen.findByText(
      'Email delivery failed. Check SMTP settings and the bound email.'
    )
  ).toBeVisible()
  expect(screen.getByRole('dialog', { name: 'Delivery details' })).toBeVisible()
  expect(screen.queryByText('alice')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  await user.click(
    within(
      screen.getByRole('dialog', { name: 'Delivery details' })
    ).getAllByRole('button', { name: /^Close$/ })[0]
  )
  await user.click(await screen.findByRole('button', { name: 'Reset' }))
  expect(screen.getByLabelText('User ID')).toHaveValue('')
  expect(screen.getByLabelText('Status')).toHaveValue('succeeded')
})

it('explains an empty warning email history', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [],
        total: 0,
        page: 1,
        size: 20,
        usernames: {},
      },
    },
  })
  renderManagement(<ModerationWarningEmails />)
  expect(await screen.findByText('No warning emails found')).toBeVisible()
  expect(
    screen.getByText(
      'No warning emails match these filters. Try another status or user.'
    )
  ).toBeVisible()
})

it('keeps source content closed for readers without the body permission', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'review-reader',
    role: 10,
    permissions: { admin_permissions: { request_moderation: { read: true } } },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 1,
            task_id: 31,
            user_id: 42,
            status: 'succeeded',
            error: '',
            created_at: 1700000000,
            updated_at: 1700000300,
          },
        ],
        total: 1,
        page: 1,
        size: 20,
        usernames: { '42': 'alice' },
      },
    },
  })
  renderManagement(<ModerationWarningEmails />)
  expect(await screen.findByText('alice')).toBeVisible()
  expect(screen.getByText('#31')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Source record #31' })
  ).not.toBeInTheDocument()
})

it('saves email warnings independently without enabling account suspension or channel restrictions', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  await user.click(screen.getByRole('tab', { name: 'Violation actions' }))
  expect(
    screen.getByRole('switch', { name: 'Send warning email' })
  ).not.toBeChecked()
  await user.click(screen.getByRole('switch', { name: 'Send warning email' }))
  expect(
    screen.getByRole('switch', {
      name: 'Require human confirmation for account actions',
    })
  ).toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({
        email_warning: true,
        disable_account: false,
        auto_restrict: false,
        actions_require_human: true,
      })
    )
  )
  expect(verification.request).not.toHaveBeenCalled()
})

it('binds account suspension policy to a single-use identity proof before saving', async () => {
  const user = userEvent.setup()
  verification.request.mockResolvedValue({ proof_token: 'test-proof' })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  await user.click(screen.getByRole('tab', { name: 'Violation actions' }))
  await user.click(screen.getByRole('switch', { name: 'Disable user account' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({ disable_account: true, email_warning: false }),
      {
        headers: { 'X-Security-Proof': 'test-proof' },
        singleUseAuthorization: true,
      }
    )
  )
  expect(verification.request).toHaveBeenCalledWith(
    expect.objectContaining({
      scope: 'admin.user.moderation',
      context: {
        policy: expect.objectContaining({
          disable_account: true,
          violation_count: 3,
        }),
      },
    })
  )
})

it('does not save an account suspension policy when verification is cancelled', async () => {
  const user = userEvent.setup()
  verification.request.mockResolvedValue(null)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor
      policy={{ ...policy, disable_account: true }}
      channels={[]}
      onClose={() => {}}
    />
  )
  await user.click(screen.getByRole('tab', { name: 'Violation actions' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(verification.request).toHaveBeenCalled())
  expect(put).not.toHaveBeenCalled()
})

it('does not let a non-root operator enable account suspension', async () => {
  useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
  const user = userEvent.setup()
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  await user.click(screen.getByRole('tab', { name: 'Violation actions' }))
  expect(
    screen.getByRole('switch', { name: 'Disable user account' })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.getByRole('switch', { name: 'Send warning email' })
  ).toBeEnabled()
})
afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
})
function renderManagement(node: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(<QueryClientProvider client={client}>{node}</QueryClientProvider>)
  return client
}

it('updates the policy enabled label when the switch is toggled', async () => {
  const user = userEvent.setup()
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  await user.click(screen.getByRole('switch', { name: 'Enabled' }))
  expect(screen.getByRole('switch', { name: 'Disabled' })).not.toBeChecked()
  await user.click(screen.getByRole('switch', { name: 'Disabled' }))
  expect(screen.getByRole('switch', { name: 'Enabled' })).toBeChecked()
})

it('offers searchable business model checkboxes from monitored channels and preserves saved models', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor
      policy={{ ...policy, models: ['retired-model'] }}
      channels={[
        {
          id: 7,
          name: 'Business',
          models: 'glm-5, gpt-5,glm-5',
          status: 1,
          review_supported: true,
        },
        {
          id: 9,
          name: 'Reviewer',
          models: 'review-a',
          status: 1,
          review_supported: true,
        },
      ]}
      onClose={() => {}}
    />
  )
  expect(screen.getByRole('checkbox', { name: 'retired-model' })).toBeChecked()
  expect(
    screen.queryByRole('checkbox', { name: 'review-a' })
  ).not.toBeInTheDocument()
  await user.type(
    screen.getByRole('textbox', { name: 'Search models...' }),
    'glm'
  )
  expect(
    screen.queryByRole('checkbox', { name: 'gpt-5' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('checkbox', { name: 'glm-5' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({ models: ['retired-model', 'glm-5'] })
    )
  )
})

it('enables per-user coverage for a legacy policy with a configurable interval', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  const coverage = screen.getByRole('switch', {
    name: 'Per-user review coverage',
  })
  expect(coverage).not.toBeChecked()
  await user.click(coverage)
  const interval = screen.getByRole('spinbutton', {
    name: 'Review interval (hours)',
  })
  expect(interval).toHaveValue(24)
  await user.clear(interval)
  await user.type(interval, '12')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenLastCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({ user_review_interval_hours: 12 })
    )
  )
  await user.click(coverage)
  expect(
    screen.queryByRole('spinbutton', { name: 'Review interval (hours)' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenLastCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({ user_review_interval_hours: 0 })
    )
  )
})

it('clears an incompatible review model after channel selection and submits a validated policy', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: policy } })
  const closed = vi.fn()
  renderManagement(
    <PolicyEditor
      policy={policy}
      channels={[
        {
          id: 7,
          name: 'Business',
          models: 'business',
          status: 1,
          review_supported: false,
        },
        {
          id: 9,
          name: 'Reviewer A',
          models: 'review-a',
          status: 1,
          review_supported: true,
        },
        {
          id: 10,
          name: 'Reviewer B',
          models: 'review-b',
          status: 1,
          review_supported: true,
        },
      ]}
      onClose={closed}
    />
  )
  await user.click(
    screen.getByRole('tab', { name: 'Review model and criteria' })
  )
  await user.selectOptions(screen.getByLabelText('Channel'), '10')
  const model = screen.getByLabelText('Model')
  expect(model).toHaveValue('')
  expect(
    within(model).queryByRole('option', { name: 'review-a' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Check the moderation limits'
  )
  expect(put).not.toHaveBeenCalled()
  await user.selectOptions(model, 'review-b')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({
        id: 3,
        version: 2,
        primary: { channel_id: 10, model: 'review-b', protocol: 'chat' },
      })
    )
  )
  await waitFor(() => expect(closed).toHaveBeenCalled())
})

it('starts with all records and resets server pagination when filters change', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { items: [], total: 45, page: 1, size: 20 },
    },
  })
  renderManagement(<ModerationRecords />)
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        review_only: false,
        page: 1,
        size: 20,
      }),
    })
  )
  await user.click(await screen.findByRole('button', { name: /next page/i }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        review_only: false,
        page: 2,
        size: 20,
      }),
    })
  )
  await user.click(screen.getByRole('button', { name: 'Filters' }))
  await user.type(screen.getByLabelText('User ID'), '15')
  await user.click(screen.getByRole('checkbox', { name: 'Needs review only' }))
  await user.click(screen.getByRole('button', { name: 'Filter' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        review_only: true,
        user_id: '15',
        page: 1,
        size: 20,
      }),
    })
  )
})

it('requires confirmation before recording a human correction and refreshes its record', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        task: {
          id: 1,
          request_id: 'server-id',
          policy_id: 3,
          version: 2,
          status: 'completed',
          verdict: 'violation',
          human_verdict: '',
          input_tokens: 10,
          output_tokens: 5,
          is_test: false,
          user_id: 15,
          channel_id: 7,
        },
        content: null,
        history: [],
        channel_attempts: [],
        policy,
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: null } })
  renderManagement(<ModerationDetail id={1} onClose={() => {}} />)
  expect(
    await screen.findByRole('button', { name: 'Review again' })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Mark false positive' }))
  const dialog = await screen.findByRole('alertdialog')
  await user.type(
    within(dialog).getByLabelText('Note'),
    'Authorized security exercise'
  )
  expect(post).not.toHaveBeenCalled()
  await user.click(
    within(dialog).getByRole('button', { name: 'Confirm correction' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/request_moderation/records/1/review',
      { verdict: 'safe', note: 'Authorized security exercise' }
    )
  )
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
})

it('downloads retained attachments only on request and does not fetch remote evidence', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        task: {
          id: 1,
          request_id: 'attachment-record',
          policy_id: 3,
          version: 2,
          status: 'completed',
          verdict: 'suspicious',
          human_verdict: '',
          input_tokens: 10,
          output_tokens: 5,
          is_test: false,
        },
        content: {
          messages: [
            {
              index: 0,
              role: 'user',
              text: '',
              attachment: {
                kind: 'file',
                name: 'evidence.pdf',
                media_type: 'application/pdf',
                data: 'data:application/pdf;base64,JVBERg==',
              },
            },
            {
              index: 1,
              role: 'user',
              text: '',
              attachment: {
                kind: 'image',
                name: 'remote.png',
                media_type: 'image/png',
                url: 'https://example.com/remote.png',
              },
            },
          ],
          coverage: {
            complete: false,
            reasons: [],
            original_bytes: 0,
            scanned_bytes: 0,
            reviewed_bytes: 0,
          },
          hits: [],
        },
        history: [],
        channel_attempts: [],
        policy,
      },
    },
  })
  const create = vi
    .spyOn(URL, 'createObjectURL')
    .mockReturnValue('blob:retained-evidence')
  const revoke = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})
  renderManagement(<ModerationDetail id={1} onClose={() => {}} />)
  const download = await screen.findByRole('button', { name: 'Download' })
  expect(create).not.toHaveBeenCalled()
  expect(
    screen.getByText(
      'Remote attachment content is not retained. Human review is required.'
    )
  ).toBeVisible()
  expect(screen.queryByRole('img')).not.toBeInTheDocument()
  await user.click(download)
  expect(create).toHaveBeenCalledWith(expect.any(Blob))
  expect(click).toHaveBeenCalledOnce()
  expect(revoke).toHaveBeenCalledWith('blob:retained-evidence')
})

it('requires confirmation for a channel restriction and preserves its source record', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(1700000000000)
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: null } })
  const closed = vi.fn()
  renderManagement(
    <RestrictionEditor
      restriction={{
        subject: 'token',
        subject_id: 19,
        channel_id: 7,
        source_task_id: 1,
      }}
      onClose={closed}
    />
  )
  await user.type(screen.getByLabelText('Reason'), 'Confirmed abuse')
  await user.click(screen.getByRole('button', { name: 'Save restriction' }))
  expect(post).not.toHaveBeenCalled()
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Continue',
    })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/request_moderation/restrictions',
      expect.objectContaining({
        subject: 'token',
        subject_id: 19,
        channel_id: 7,
        source_task_id: 1,
        expires_at: 1700086400,
        reason: 'Confirmed abuse',
      })
    )
  )
  await waitFor(() => expect(closed).toHaveBeenCalled())
  now.mockRestore()
})

it('keeps an existing permanent restriction permanent when editing', () => {
  renderManagement(
    <RestrictionEditor
      restriction={{
        id: 8,
        subject: 'user',
        subject_id: 15,
        channel_id: 7,
        expires_at: 0,
      }}
      onClose={() => {}}
    />
  )
  expect(
    screen.getByLabelText('Restriction hours (0 = permanent)')
  ).toHaveValue(0)
})

const config: ModerationConfig = {
  enabled: false,
  queue_tasks: 128,
  queue_bytes: 67108864,
  max_body_bytes: 2097152,
  scan_bytes: 524288,
  review_bytes: 32768,
  workers: 2,
  global_concurrency: 4,
  max_pending_tasks: 10000,
  max_stored_bytes: 1073741824,
  daily_calls: 10000,
  daily_tokens: 20000000,
  pending_hours: 24,
  body_hours: 72,
  evidence_hours: 168,
  record_days: 30,
}

it('keeps advanced limits when enabling moderation without expanding advanced settings', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/channels')
        ? []
        : { config, policies: [], default_policy: policy },
    },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(<ModerationSettings />)
  await user.click(
    await screen.findByRole('tab', { name: 'Moderation settings' })
  )
  expect(
    screen.queryByLabelText('Daily reported token budget')
  ).not.toBeInTheDocument()
  expect(screen.getByLabelText('Daily model call budget')).toBeVisible()
  await user.click(
    screen.getByRole('switch', { name: 'Enable request moderation' })
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/request_moderation/settings', {
      ...config,
      enabled: true,
    })
  )
})

it('restores server defaults without saving or changing the enabled switch', async () => {
  const user = userEvent.setup()
  const defaults = {
    ...config,
    daily_tokens: 90000000,
    queue_tasks: 32,
    workers: 1,
    review_bytes: 524288,
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/channels')
        ? []
        : {
            config: { ...config, enabled: true },
            default_config: defaults,
            policies: [],
            default_policy: policy,
          },
    },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(<ModerationSettings />)
  await user.click(
    await screen.findByRole('tab', { name: 'Moderation settings' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Advanced settings' })
  )
  await user.click(screen.getByRole('button', { name: 'Restore defaults' }))
  expect(screen.getByLabelText('Workers per instance')).toHaveValue(1)
  expect(
    screen.getByRole('switch', { name: 'Enable request moderation' })
  ).toBeChecked()
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/request_moderation/settings', {
      ...defaults,
      daily_tokens: config.daily_tokens,
      enabled: true,
    })
  )
})

it('saves the selected Responses review protocol', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(
    <PolicyEditor policy={policy} channels={[]} onClose={() => {}} />
  )
  await user.click(
    screen.getByRole('tab', { name: 'Review model and criteria' })
  )
  const protocol = screen.getAllByLabelText('Review protocol')[0]
  expect(protocol).toHaveValue('chat')
  await user.selectOptions(protocol, 'responses')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/request_moderation/policies',
      expect.objectContaining({
        primary: { ...policy.primary, protocol: 'responses' },
      })
    )
  )
})

it('shows grouped advanced settings and blocks inconsistent retention limits', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/channels')
        ? []
        : { config, policies: [], default_policy: policy },
    },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderManagement(<ModerationSettings />)
  await user.click(
    await screen.findByRole('tab', { name: 'Moderation settings' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Advanced settings' })
  )
  expect(screen.getByRole('group', { name: 'Data retention' })).toBeVisible()
  const input = screen.getByLabelText('Violation evidence retention (hours)')
  await user.clear(input)
  await user.type(input, '1')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Check the moderation limits'
  )
  expect(put).not.toHaveBeenCalled()
})

it('shows today’s reported tokens in the overview for either time range', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        available: true,
        healthy: true,
        memory_paused: true,
        dashboard: {
          enqueued: 0,
          completed: 0,
          failed: 0,
          uncertain: 0,
          today_usage: {
            input_tokens: 567786180,
            output_tokens: 11692872,
            total_tokens: 579479052,
          },
          failures: [],
          verdicts: [],
          trend: [],
        },
        config,
        queue_tasks: 0,
        queue_bytes: 0,
        budget: {
          calls: 0,
          tokens: 274790955,
          unknown_calls: 0,
          reserved_tokens: 0,
        },
        counters: [],
        local_counters: {},
        statuses: [],
        verdicts: [],
        oldest_pending: 0,
      },
    },
  })
  const configure = vi.fn()
  const user = userEvent.setup()
  renderManagement(<ModerationOverview onConfigure={configure} />)
  expect(await screen.findByText('Reported tokens today')).toBeVisible()
  expect(screen.getByText('Since 00:00 Beijing Time')).toBeVisible()
  expect(screen.getByText('579,479,052')).toBeVisible()
  expect(screen.getByText('567,786,180')).toBeVisible()
  expect(screen.getByText('11,692,872')).toBeVisible()
  expect(
    screen.getByText('Moderation paused to protect gateway memory')
  ).toBeVisible()
  expect(screen.getByText('No moderation activity yet')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Configure moderation' }))
  expect(configure).toHaveBeenCalledOnce()
  await user.selectOptions(screen.getByLabelText('Time range'), '168')
  expect(get).toHaveBeenLastCalledWith('/api/request_moderation/overview', {
    params: { hours: 168 },
  })
  expect(await screen.findByText('579,479,052')).toBeVisible()
  await user.click(screen.getByText('Runtime diagnostics'))
  expect(screen.getByText('Reserved model calls today (UTC)')).toBeVisible()
  expect(screen.queryByText('274,790,955')).not.toBeInTheDocument()
})

it('resets date and identity filters together when Reset is pressed', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  renderManagement(<ModerationRecords />)
  await user.click(screen.getByRole('button', { name: 'Filters' }))
  await user.type(screen.getByLabelText('User ID'), '42')
  await user.click(screen.getByRole('button', { name: /^Filter$/ }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        review_only: false,
        user_id: '42',
        page: 1,
        size: 20,
      }),
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(screen.getByLabelText('User ID')).toHaveValue(null)
  expect(screen.getByLabelText('Start time')).toHaveValue('')
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/request_moderation/records', {
      params: expect.objectContaining({
        review_only: false,
        page: 1,
        size: 20,
      }),
    })
  )
})

it('shows a readable upstream review failure and allows another test', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { task: { id: 5 }, selection: 'sample', content: { hits: [] } },
    },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        task: { status: 'failed', verdict: '', error: 'invalid_result_json' },
        history: [],
      },
    },
  })
  renderManagement(<ModerationTest getPolicy={() => policy} />)
  await user.click(screen.getByRole('button', { name: 'Test review model' }))
  expect(
    await screen.findByText(
      'The review model did not return valid JSON. Check whether the upstream blocked the content or use another review model.'
    )
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Test review model' })
  ).toBeEnabled()
})
