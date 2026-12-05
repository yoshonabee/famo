import { isCloudWeb } from '@/lib/environment'

export type DiagnosticsStatus = {
  crash_reporting: boolean
  usage_statistics: boolean
  crash_available: boolean
  stats_available: boolean
  notice_pending: boolean
  install_id?: string
  log_dir: string
}

async function call<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(
    `/api/diagnostics${path}`,
    body === undefined
      ? undefined
      : {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
        },
  )
  if (!res.ok) throw new Error(`diagnostics ${res.status}`)
  return (await res.json()) as T
}

export const readDiagnostics = () => call<DiagnosticsStatus>('')
export const saveDiagnostics = (
  change: Partial<
    Pick<DiagnosticsStatus, 'crash_reporting' | 'usage_statistics'>
  >,
) => call<DiagnosticsStatus>('/settings', change)
export const resetInstallId = () =>
  call<DiagnosticsStatus>('/reset-install-id', {})
export const dismissDiagnosticsNotice = () =>
  call<DiagnosticsStatus>('/notice-seen', {})

type ErrorLike = { name?: unknown; message?: unknown; stack?: unknown }

// Forwards an unhandled frontend error to the local backend. The backend
// scrubs it, always writes it to the local log, and sends it onward only when
// the user opted in to crash reports. A message is sent only for the error's
// own text; no application state is attached.
export function forwardFrontendError(value: unknown) {
  const error: ErrorLike =
    typeof value === 'object' && value !== null ? value : { message: value }
  const text = (field: unknown) => (typeof field === 'string' ? field : '')
  void fetch('/api/diagnostics/frontend-error', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      name: text(error.name) || 'Error',
      message: text(error.message).slice(0, 500),
      stack: text(error.stack).slice(0, 8192),
    }),
    keepalive: true,
  }).catch(() => undefined)
}

// Reports at most `limit` distinct errors per page load so a render loop
// cannot flood the backend.
export function installErrorReporting(limit = 10) {
  if (isCloudWeb) return
  const seen = new Set<string>()
  const report = (value: unknown) => {
    const key = String(
      (value as ErrorLike | null)?.stack ??
        (value as ErrorLike | null)?.message ??
        value,
    )
    if (seen.has(key) || seen.size >= limit) return
    seen.add(key)
    forwardFrontendError(value)
  }
  window.addEventListener('error', (event) =>
    report(event.error ?? event.message),
  )
  window.addEventListener('unhandledrejection', (event) => report(event.reason))
}
