export interface RateLimitBindings {
  SYNC_ACCOUNT_RATE_LIMITER?: RateLimit
  SYNC_IP_RATE_LIMITER?: RateLimit
}

/**
 * Checks a Workers Rate Limiting binding. The binding counts per Cloudflare
 * location and is eventually consistent, which is enough to absorb runaway
 * clients without adding a Durable Object round trip to every request. A
 * deployment without the binding is not limited.
 */
export async function allowed(
  limiter: RateLimit | undefined,
  key: string,
): Promise<boolean> {
  if (!limiter) return true
  try {
    return (await limiter.limit({ key })).success
  } catch {
    // Fail open: a limiter outage must not stop sync.
    return true
  }
}

export function rateLimited(retryAfter: number) {
  return new Response(
    JSON.stringify({ error: 'Too many sync requests', code: 'rate_limited' }),
    {
      status: 429,
      headers: {
        'Content-Type': 'application/json',
        'Cache-Control': 'no-store',
        'Retry-After': String(retryAfter),
      },
    },
  )
}
