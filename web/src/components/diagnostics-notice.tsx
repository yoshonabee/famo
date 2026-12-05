import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { diagnosticsQueryKey } from '@/components/diagnostics-preferences'
import { openSettingsEvent } from '@/lib/desktop'
import { dismissDiagnosticsNotice, readDiagnostics } from '@/lib/diagnostics'
import { useLanguage } from '@/lib/i18n'

// Shown once, and only in builds that have a remote sink configured. Both
// options stay off until the user turns them on in Settings.
export function DiagnosticsNotice() {
  const { t } = useLanguage()
  const client = useQueryClient()
  const status = useQuery({
    queryKey: diagnosticsQueryKey,
    queryFn: readDiagnostics,
    retry: false,
  })
  const dismiss = useMutation({
    mutationFn: dismissDiagnosticsNotice,
    onSuccess: (next) => client.setQueryData(diagnosticsQueryKey, next),
  })
  if (!status.data?.notice_pending || dismiss.isSuccess) return null

  return (
    <section className="diagnostics-notice" aria-label={t('diagnosticsNotice')}>
      <h2>{t('diagnosticsNoticeTitle')}</h2>
      <p>{t('diagnosticsNoticeBody')}</p>
      <div className="diagnostics-notice-actions">
        <Button
          type="button"
          size="sm"
          onClick={() => {
            dismiss.mutate()
            window.dispatchEvent(new Event(openSettingsEvent))
          }}
        >
          {t('diagnosticsNoticeOpen')}
        </Button>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={dismiss.isPending}
          onClick={() => dismiss.mutate()}
        >
          {t('diagnosticsNoticeDismiss')}
        </Button>
      </div>
    </section>
  )
}
