import { describe, expect, test } from 'vitest'

import { getIframeSandbox } from '../iframe-sandbox'

describe('iframe sandbox', () => {
  test('allows an external HTTPS chat to retain its own storage', () => {
    expect(
      getIframeSandbox('https://chat.example.com/', 'https://api.example.com')
    ).toContain('allow-same-origin')
  })

  test.each([
    '/chat',
    'https://api.example.com/chat',
    'about:blank',
    'data:text/html,test',
    'javascript:void(0)',
    'http://[',
  ])('isolates same-origin, opaque or invalid content: %s', (src) => {
    const sandbox = getIframeSandbox(src, 'https://api.example.com')
    expect(sandbox).toContain('allow-scripts')
    expect(sandbox).not.toContain('allow-same-origin')
    expect(sandbox).not.toContain('allow-top-navigation')
  })
})
