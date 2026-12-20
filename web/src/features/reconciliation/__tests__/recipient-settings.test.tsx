import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { RecipientSettings } from '../recipient-settings'

const { get, put } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: { get, put } }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))
afterEach(cleanup)

it('keeps an edited address after a failed save and confirms the accepted address on retry', async () => {
  get.mockResolvedValue({
    data: { success: true, data: { recipient: 'old@example.test' } },
  })
  put.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({
    data: { success: true, data: { recipient: 'finance@example.test' } },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RecipientSettings />
    </QueryClientProvider>
  )
  const input = await screen.findByRole('textbox', {
    name: 'Notification Email',
  })
  const button = screen.getByRole('button', { name: 'Save changes' })
  expect(input).toHaveValue('old@example.test')
  expect(button).toBeDisabled()
  fireEvent.change(input, { target: { value: 'finance@example.test' } })
  fireEvent.click(button)
  expect(await screen.findByRole('alert')).toHaveTextContent('offline')
  expect(input).toHaveValue('finance@example.test')
  fireEvent.click(button)
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Saved successfully'
  )
  expect(put).toHaveBeenLastCalledWith('/api/reconciliation/settings', {
    recipient: 'finance@example.test',
  })
  expect(button).toBeDisabled()
})
