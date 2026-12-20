import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { SourceSettings } from '../source-settings'

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: { get, post } }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))
afterEach(cleanup)

it('switches a shared wallet to manual collection without requiring a channel or issuing a duplicate save', async () => {
  let row = { account: 'shared', mode: 'newapi_wallet', channel_id: 71 }
  get.mockImplementation(async () => ({ data: { success: true, data: [row] } }))
  post.mockImplementation(async (_path, source) => {
    row = source
    return { data: { success: true, data: source } }
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SourceSettings />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: /Configure/ }))
  fireEvent.change(await screen.findByLabelText('Account'), {
    target: { value: 'shared' },
  })
  expect(screen.getByLabelText('Channel ID')).toHaveValue(71)
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  fireEvent.change(screen.getByLabelText('Mode'), {
    target: { value: 'manual' },
  })
  expect(screen.queryByLabelText('Channel ID')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Saved successfully'
  )
  expect(post).toHaveBeenCalledWith('/api/reconciliation/sources', {
    account: 'shared',
    mode: 'manual',
    channel_id: 0,
  })
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
})
