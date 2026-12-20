import { describe, expect, test } from 'vitest'

import { computeCacheRates, formatCacheRate } from '../format'

describe('cache rates in historical and current logs', () => {
  test('uses total input for OpenAI and uncached input plus cache for Claude', () => {
    expect(computeCacheRates(100000, { cache_tokens: 71000 })).toMatchObject({
      readRate: 0.71,
      creationRate: 0,
    })
    expect(
      computeCacheRates(20000, {
        claude: true,
        cache_tokens: 60000,
        cache_creation_tokens: 20000,
      })
    ).toMatchObject({ inputTokens: 100000, readRate: 0.6, creationRate: 0.2 })
    expect(
      computeCacheRates(20000, {
        usage_semantic: 'anthropic',
        cache_tokens: 60000,
        cache_creation_tokens: 20000,
      })
    ).toMatchObject({ inputTokens: 100000, readRate: 0.6, creationRate: 0.2 })
  })

  test('prefers explicit input totals and does not double-count split writes', () => {
    expect(
      computeCacheRates(100000, {
        input_tokens_total: 100000,
        claude: true,
        cache_tokens: 60000,
        cache_creation_tokens: 20000,
        cache_creation_tokens_5m: 15000,
        cache_creation_tokens_1h: 5000,
        cache_write_tokens: 20000,
      })
    ).toMatchObject({ inputTokens: 100000, readRate: 0.6, creationRate: 0.2 })
  })

  test('handles fully cached Claude input and missing usage', () => {
    expect(
      computeCacheRates(0, { claude: true, cache_tokens: 100 })
    ).toMatchObject({
      readRate: 1,
      creationRate: 0,
    })
    expect(computeCacheRates(0, null)).toMatchObject({
      readRate: null,
      creationRate: null,
    })
    expect(formatCacheRate(null)).toBeNull()
    expect(formatCacheRate(Number.NaN)).toBeNull()
    expect(formatCacheRate(0.71)).toBe('71.0%')
  })
})
