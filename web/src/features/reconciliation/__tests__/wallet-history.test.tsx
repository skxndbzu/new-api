import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { WalletHistory } from '../wallet-history'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: { get } }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))
afterEach(cleanup)

it('starts a filtered user search on the first page after viewing older entries', async () => {
  get.mockImplementation(async (_path, { params }) => ({
    data: {
      success: true,
      data: {
        next_cursor: params.before_id === 0 && params.user_id === '0' ? 55 : 0,
        rows: [
          {
            id: 1,
            user_id: 12,
            recorded_at: 1200,
            balance_before: 20,
            balance_after: 30,
            checked_at: null,
            difference: 0,
            reason: '',
            source: `receipt-${params.user_id}-${params.before_id}`,
          },
        ],
      },
    },
  }))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <WalletHistory day='2026-12-10' quotaPerUSD={500_000} />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: /Details/ }))
  await screen.findByText('receipt-0-0')
  expect(screen.getByText('$0.00004 → $0.00006')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
  await screen.findByText('receipt-0-55')
  fireEvent.change(screen.getByLabelText('User ID'), {
    target: { value: '12' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Search' }))
  await screen.findByText('receipt-12-0')
  expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled()
  expect(screen.getByText('Pending')).toBeInTheDocument()
})
