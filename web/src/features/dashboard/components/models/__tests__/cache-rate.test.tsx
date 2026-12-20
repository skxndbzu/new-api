import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CacheRateCharts } from '../cache-rate-charts'

vi.mock('@visactor/react-vchart', () => ({
  VChart: () => <div aria-label='Cache trend chart' />,
}))
vi.mock('@/lib/use-chart-theme', () => ({
  useChartTheme: () => ({ resolvedTheme: 'light', themeReady: true }),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

function renderCharts() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <CacheRateCharts
        data={[
          {
            created_at: 1767225600,
            model_name: 'gpt',
            count: 20,
            cache_stats_count: 2,
            prompt_tokens: 100,
            cache_read_tokens: 71,
            cache_hit_count: 1,
          },
        ]}
        filters={{ username: 'alice' }}
      />
    </QueryClientProvider>
  )
}

describe('cache analytics navigation', () => {
  beforeEach(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'alice', role: 10 } as never)
  })
  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    useAuthStore.getState().auth.setUser(null)
  })

  test('loads channel data only when selected and retains the username filter', async () => {
    const user = userEvent.setup()
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: [
          {
            channel_id: 12,
            channel_name: 'primary',
            created_at: 1767225600,
            prompt_tokens: 100,
            cache_read_tokens: 71,
            cache_stats_count: 2,
          },
        ],
      },
    })
    renderCharts()
    expect(get).not.toHaveBeenCalled()
    await user.click(screen.getByRole('tab', { name: 'By channel' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/data/channel',
        expect.objectContaining({
          params: expect.objectContaining({ username: 'alice' }),
        })
      )
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Cache trend chart')).toBeVisible()
    )
    await user.click(screen.getByRole('tab', { name: 'Cache Creation Rate' }))
    expect(
      screen.getByRole('tab', { name: 'Cache Creation Rate' })
    ).toHaveAttribute('aria-selected', 'true')
  })

  test('regular users see only model and own-group dimensions', async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'bob', role: 1 } as never)
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true, data: [] } })
    renderCharts()
    expect(
      screen.queryByRole('tab', { name: 'By channel' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('tab', { name: 'By user' })
    ).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('tab', { name: 'By group' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/data/group/self',
        expect.objectContaining({
          params: expect.not.objectContaining({ username: expect.anything() }),
        })
      )
    )
    await waitFor(() =>
      expect(screen.getByText('No cache data available')).toBeVisible()
    )
  })

  test('failed queries show an error rather than an empty chart', async () => {
    vi.spyOn(api, 'get').mockRejectedValue(new Error('unavailable'))
    renderCharts()
    await userEvent.click(screen.getByRole('tab', { name: 'By channel' }))
    await waitFor(() =>
      expect(screen.getByText('Failed to load cache analytics')).toBeVisible()
    )
    expect(
      screen.queryByText('No cache data available')
    ).not.toBeInTheDocument()
  })
})
