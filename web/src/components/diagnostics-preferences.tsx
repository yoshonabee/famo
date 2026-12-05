import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  readDiagnostics,
  resetInstallId,
  saveDiagnostics,
  type DiagnosticsStatus,
} from '@/lib/diagnostics'
import { useLanguage } from '@/lib/i18n'

export const diagnosticsQueryKey = ['diagnostics']

export function DiagnosticsPreferences() {
  const { t } = useLanguage()
  const client = useQueryClient()
  const status = useQuery({
    queryKey: diagnosticsQueryKey,
    queryFn: readDiagnostics,
    staleTime: 0,
    retry: false,
  })
  const update = (next: DiagnosticsStatus) =>
    client.setQueryData(diagnosticsQueryKey, next)
  const save = useMutation({ mutationFn: saveDiagnostics, onSuccess: update })
  const reset = useMutation({ mutationFn: resetInstallId, onSuccess: update })
  const data = status.data
  if (status.isPending) return null
  const busy = save.isPending || reset.isPending

  return (
    <section aria-labelledby="preferences-diagnostics-heading">
      <h3 id="preferences-diagnostics-heading">{t('diagnostics')}</h3>
      <div className="preferences-card">
        {data ? (
          <>
            <p className="preferences-description">
              {t('diagnosticsLocalLog', data.log_dir)}
            </p>
            {!data.crash_available && !data.stats_available && (
              <p className="preferences-description">
                {t('diagnosticsUnconfigured')}
              </p>
            )}
            <label className="preferences-checkbox">
              <Checkbox
                checked={data.crash_reporting}
                disabled={!data.crash_available || busy}
                aria-describedby="diagnostics-crash-description"
                onCheckedChange={(checked) =>
                  save.mutate({ crash_reporting: checked === true })
                }
              />
              <span>{t('diagnosticsCrashReports')}</span>
            </label>
            <p
              id="diagnostics-crash-description"
              className="preferences-description"
            >
              {t('diagnosticsCrashDescription')}
            </p>
            <label className="preferences-checkbox">
              <Checkbox
                checked={data.usage_statistics}
                disabled={!data.stats_available || busy}
                aria-describedby="diagnostics-usage-description"
                onCheckedChange={(checked) =>
                  save.mutate({ usage_statistics: checked === true })
                }
              />
              <span>{t('diagnosticsUsageStatistics')}</span>
            </label>
            <p
              id="diagnostics-usage-description"
              className="preferences-description"
            >
              {t('diagnosticsUsageDescription')}
            </p>
            {data.usage_statistics && data.install_id && (
              <div className="diagnostics-install-id">
                <code>{t('diagnosticsInstallId', data.install_id)}</code>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onClick={() => reset.mutate()}
                >
                  {t('diagnosticsResetInstallId')}
                </Button>
              </div>
            )}
            <p className="preferences-description">{t('diagnosticsDocs')}</p>
          </>
        ) : (
          <p className="inline-edit-error" role="alert">
            {t('diagnosticsLoadFailed')}
          </p>
        )}
        {(save.isError || reset.isError) && (
          <p className="inline-edit-error" role="alert">
            {t('diagnosticsSaveFailed')}
          </p>
        )}
      </div>
    </section>
  )
}
