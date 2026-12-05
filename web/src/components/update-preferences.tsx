import { useMutation, useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  checkForUpdates,
  readUpdaterStatus,
  setAutomaticUpdateChecks,
} from '@/lib/desktop'
import { useLanguage } from '@/lib/i18n'

export function UpdatePreferences() {
  const { t } = useLanguage()
  const status = useQuery({
    queryKey: ['updater-status'],
    queryFn: readUpdaterStatus,
    staleTime: 0,
  })
  const { refetch } = status
  const save = useMutation({
    mutationFn: setAutomaticUpdateChecks,
    onSettled: async () => {
      await refetch()
    },
  })
  const check = useMutation({ mutationFn: checkForUpdates })
  const available = status.data?.available === true

  return (
    <section aria-labelledby="preferences-updates-heading">
      <h3 id="preferences-updates-heading">{t('updates')}</h3>
      <div className="preferences-card">
        {status.data?.version && (
          <p className="preferences-description">
            {t('updatesCurrentVersion', status.data.version)}
          </p>
        )}
        {status.isPending && <p role="status">{t('loading')}</p>}
        {status.data && !available && (
          <p className="preferences-description">{t('updatesUnavailable')}</p>
        )}
        {available && (
          <>
            <label className="preferences-checkbox">
              <Checkbox
                checked={status.data?.automatic_checks === true}
                disabled={save.isPending}
                onCheckedChange={(checked) => save.mutate(checked === true)}
              />
              <span>{t('updatesAutomaticChecks')}</span>
            </label>
            <div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={check.isPending}
                onClick={() => check.mutate()}
              >
                {t('updatesCheckNow')}
              </Button>
            </div>
          </>
        )}
        {status.isError && (
          <p className="inline-edit-error" role="alert">
            {t('updatesLoadFailed')}
          </p>
        )}
        {save.isError && (
          <p className="inline-edit-error" role="alert">
            {t('updatesSaveFailed')}
          </p>
        )}
        {check.isError && (
          <p className="inline-edit-error" role="alert">
            {t('updatesCheckFailed')}
          </p>
        )}
      </div>
    </section>
  )
}
