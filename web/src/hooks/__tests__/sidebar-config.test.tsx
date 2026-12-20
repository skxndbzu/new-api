/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  parseSidebarModulesAdmin,
  serializeSidebarModulesAdmin,
} from '@/features/system-settings/maintenance/config'
import { useAuthStore } from '@/stores/auth-store'

import { useSidebarConfig } from '../use-sidebar-config'
import { useSidebarData } from '../use-sidebar-data'

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})

function sidebarFor(admin?: object, user?: object, canConfigure = true) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {
    SidebarModulesAdmin: admin ? JSON.stringify(admin) : '',
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'alice',
    role: 1,
    permissions: { sidebar_settings: canConfigure },
    sidebar_modules: user ? JSON.stringify(user) : '',
  })
  function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        {props.children}
      </QueryClientProvider>
    )
  }
  const result = renderHook(
    () => useSidebarConfig(useSidebarData().navGroups),
    { wrapper: Wrapper }
  )
  return result
}

describe('security sidebar visibility', () => {
  it('old configurations show Security & Access immediately after Profile and keep API Keys', () => {
    const { result } = sidebarFor(
      { personal: { enabled: true, personal: true, topup: true } },
      { personal: { enabled: true, personal: true } }
    )
    const personal =
      result.current.find((group) => group.id === 'personal')?.items ?? []
    const profileIndex = personal.findIndex((item) => item.title === 'Profile')
    expect(profileIndex).toBeGreaterThanOrEqual(0)
    expect(personal[profileIndex + 1]?.title).toBe('Security & Access')
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'API Keys')
    ).toBe(true)
  })
  it.each([
    [{ personal: { enabled: true, security: false } }, undefined],
    [{ personal: { enabled: false } }, { personal: { security: true } }],
    [undefined, { personal: { enabled: true, security: false } }],
    [undefined, { personal: { enabled: false } }],
  ])(
    'admin or user disablement hides Security & Access (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .flatMap((group) => group.items)
          .some((item) => item.title === 'Security & Access')
      ).toBe(false)
    }
  )
  it('users without sidebar configuration permission retain the admin view', () => {
    const { result } = sidebarFor(
      undefined,
      { personal: { security: false } },
      false
    )
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'Security & Access')
    ).toBe(true)
  })
})

describe('moderation log navigation', () => {
  it.each([undefined, { console: { enabled: true, audit: true, log: true } }])(
    'does not restore the removed Audit Logs link from legacy settings (%j)',
    (config) => {
      const { result } = sidebarFor(config, { console: { audit: true } })
      const items = result.current.flatMap((group) => group.items)
      expect(items.some((item) => item.title === 'Audit Logs')).toBe(false)
      expect(items.some((item) => item.title === 'Usage Logs')).toBe(true)
    }
  )
  it('removes the obsolete display toggle while preserving other module settings', () => {
    const config = parseSidebarModulesAdmin(
      '{"console":{"enabled":true,"audit":true,"log":false}}'
    )
    expect(config.console).not.toHaveProperty('audit')
    expect(config.console.log).toBe(false)
    expect(
      parseSidebarModulesAdmin(serializeSidebarModulesAdmin(config)).console
    ).not.toHaveProperty('audit')
  })
  it('keeps request moderation as the administrator entry for review records', () => {
    const { result } = renderHook(() => useSidebarData())
    const items = result.current.navGroups.flatMap((group) => group.items)
    expect(
      items.find((item) => item.title === 'Request moderation')
    ).toMatchObject({ url: '/request-moderation', requiredRole: 10 })
  })
})
