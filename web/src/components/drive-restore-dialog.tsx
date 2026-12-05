import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { driveBackupCall, notifyTasksChanged } from '@/lib/desktop'
import { useLanguage, type Translator } from '@/lib/i18n'

type DriveBackupFile = {
  id: string
  name: string
  size: number
  created_at: string
  app_version: string
}
type DriveBackupList = { backups: DriveBackupFile[]; sync_enabled: boolean }
type RestoreOutcome = { safety_copy: string; sync_enabled: boolean }

// The native service prefixes refusals with "[code:arg:arg] message".
function restoreErrorText(error: Error | null, t: Translator) {
  const match = /^\[([a-z_]+)((?::\d+)*)\] /.exec(error?.message ?? '')
  const args = match?.[2].split(':').slice(1) ?? []
  switch (match?.[1]) {
    case 'invalid_backup':
      return t('driveRestoreErrorInvalid')
    case 'schema_too_new':
      return t('driveRestoreErrorTooNew', args[0] ?? '?', args[1] ?? '?')
    case 'sync_mismatch':
      return t('driveRestoreErrorSyncMismatch')
    case 'safety_copy_failed':
      return t('driveRestoreErrorSafetyCopy')
    default:
      return match
        ? (error?.message.slice(match[0].length) ?? '')
        : (error?.message ?? '')
  }
}

function formatSize(bytes: number, locale: string) {
  const units = ['B', 'KB', 'MB', 'GB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  const digits = unit === 0 || value >= 10 ? 0 : 1
  return `${new Intl.NumberFormat(locale, { maximumFractionDigits: digits }).format(value)} ${units[unit]}`
}

export function DriveRestoreDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t, locale, errorText } = useLanguage()
  const queryClient = useQueryClient()
  const [selected, setSelected] = useState<DriveBackupFile | null>(null)
  const list = useQuery({
    queryKey: ['drive-backups'],
    queryFn: () => driveBackupCall<DriveBackupList>('List'),
    enabled: open,
    gcTime: 0,
    refetchOnWindowFocus: false,
    retry: false,
  })
  const restore = useMutation({
    mutationFn: (backup: DriveBackupFile) =>
      driveBackupCall<RestoreOutcome>('Restore', undefined, backup.id),
    onSuccess: async () => {
      // The database file was replaced, so nothing cached is trustworthy.
      await queryClient.invalidateQueries()
      await notifyTasksChanged()
    },
  })
  const dateText = (backup: DriveBackupFile) =>
    new Date(backup.created_at).toLocaleString(locale, {
      dateStyle: 'medium',
      timeStyle: 'short',
    })
  const busy = restore.isPending
  const done = restore.isSuccess && selected !== null

  function close(next: boolean) {
    if (busy) return
    if (next) return onOpenChange(true)
    setSelected(null)
    restore.reset()
    onOpenChange(false)
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent
        className="max-w-lg"
        onInteractOutside={(event) => busy && event.preventDefault()}
        onEscapeKeyDown={(event) => busy && event.preventDefault()}
      >
        <DialogTitle className="dialog-title">
          {selected && !done
            ? t('driveRestoreConfirmTitle', dateText(selected))
            : t('driveRestoreTitle')}
        </DialogTitle>
        <DialogDescription className="preferences-description">
          {selected && !done
            ? t('driveRestoreConfirmBody')
            : t('driveRestoreDescription')}
        </DialogDescription>

        {done && (
          <div role="status" className="restore-result">
            <p>{t('driveRestoreDone', dateText(selected))}</p>
            <p>{t('driveRestoreSafetyCopySaved', restore.data.safety_copy)}</p>
            {restore.data.sync_enabled && <p>{t('driveRestoreSyncBody')}</p>}
          </div>
        )}

        {!selected && (
          <div className="restore-list-area">
            {list.isPending && <p role="status">{t('driveRestoreLoading')}</p>}
            {list.isError && (
              <p role="alert" className="inline-edit-error">
                {errorText(list.error)}
              </p>
            )}
            {list.data && list.data.backups.length === 0 && (
              <p>{t('driveRestoreEmpty')}</p>
            )}
            {list.data && list.data.backups.length > 0 && (
              <ul
                className="restore-list"
                aria-label={t('driveRestoreListLabel')}
              >
                {list.data.backups.map((backup) => (
                  <li key={backup.id}>
                    <div>
                      <strong>{dateText(backup)}</strong>
                      <span>
                        {formatSize(backup.size, locale)} ·{' '}
                        {backup.app_version
                          ? t('driveRestoreVersion', backup.app_version)
                          : t('driveRestoreUnknownVersion')}
                      </span>
                    </div>
                    <Button
                      size="sm"
                      variant="outline"
                      aria-label={t('driveRestoreItem', dateText(backup))}
                      onClick={() => {
                        restore.reset()
                        setSelected(backup)
                      }}
                    >
                      {t('driveRestore')}
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            <div className="restore-actions">
              {list.isError && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void list.refetch()}
                >
                  {t('driveRestoreRetry')}
                </Button>
              )}
              <Button variant="outline" size="sm" onClick={() => close(false)}>
                {t('close')}
              </Button>
            </div>
          </div>
        )}

        {selected && !done && (
          <div className="restore-confirm">
            <p>{t('driveRestoreSafetyCopy')}</p>
            {list.data?.sync_enabled && (
              <div role="note" className="restore-warning">
                <strong>{t('driveRestoreSyncTitle')}</strong>
                <p>{t('driveRestoreSyncBody')}</p>
              </div>
            )}
            {busy && <p role="status">{t('driveRestoreWorking')}</p>}
            {restore.isError && (
              <p role="alert" className="inline-edit-error">
                {restoreErrorText(restore.error, t)}
              </p>
            )}
            <div className="restore-actions">
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => {
                  restore.reset()
                  setSelected(null)
                }}
              >
                {t('driveRestoreBack')}
              </Button>
              <Button
                className="bg-red-700 text-white hover:bg-red-800"
                disabled={busy}
                onClick={() => restore.mutate(selected)}
              >
                {t('driveRestoreConfirm')}
              </Button>
            </div>
          </div>
        )}

        {done && (
          <div className="restore-actions">
            <Button onClick={() => close(false)}>{t('close')}</Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
