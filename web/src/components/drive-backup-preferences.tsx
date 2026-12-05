import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { DriveRestoreDialog } from '@/components/drive-restore-dialog'
import { Button } from '@/components/ui/button'
import { driveBackupCall } from '@/lib/desktop'
import { useLanguage } from '@/lib/i18n'

type BackupResult = { name: string; url: string }

export function DriveBackupPreferences({ active }: { active: boolean }) {
  const { t } = useLanguage()
  const queryClient = useQueryClient()
  const pending = useRef<AbortController | null>(null)
  const [restoring, setRestoring] = useState(false)
  const connection = useQuery({
    queryKey: ['drive-backup-connected'],
    queryFn: () => driveBackupCall<boolean>('Connected'),
    enabled: active,
    refetchOnWindowFocus: false,
    retry: false,
  })
  const operation = useMutation({
    mutationFn: async (method: 'Connect' | 'Disconnect' | 'Backup') => {
      const controller = new AbortController()
      pending.current = controller
      try {
        if (method === 'Backup')
          return await driveBackupCall<BackupResult>(method, controller.signal)
        await driveBackupCall<void>(method, controller.signal)
        return null
      } catch (error) {
        if (controller.signal.aborted) return null
        throw error
      } finally {
        pending.current = null
      }
    },
    onSettled: () =>
      queryClient.invalidateQueries({ queryKey: ['drive-backup-connected'] }),
  })
  const connected = connection.data === true
  const busy = operation.isPending
  return (
    <section aria-labelledby="drive-backup-heading">
      <h3 id="drive-backup-heading">{t('driveBackup')}</h3>
      <div className="preferences-card backup-preferences">
        <p className="preferences-description">{t('driveBackupDescription')}</p>
        {!connected && (
          <p className="preferences-description">
            {t('driveBackupSetup')}{' '}
            <a href="https://developers.google.com/identity/protocols/oauth2/native-app#creatingcred">
              {t('driveBackupSetupLink')}
            </a>
          </p>
        )}
        <div className="backup-actions">
          {connected && (
            <Button
              size="sm"
              disabled={busy}
              onClick={() => operation.mutate('Backup')}
            >
              {t('driveBackupNow')}
            </Button>
          )}
          {connected && (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => setRestoring(true)}
            >
              {t('driveRestore')}
            </Button>
          )}
          <Button
            variant="outline"
            size="sm"
            disabled={busy || connection.isPending}
            onClick={() => operation.mutate('Connect')}
          >
            {connected
              ? t('driveBackupReauthorize')
              : t('driveBackupChooseClient')}
          </Button>
          {(connected || connection.isError) && (
            <Button
              variant="ghost"
              size="sm"
              disabled={busy}
              onClick={() => operation.mutate('Disconnect')}
            >
              {t('driveBackupDisconnect')}
            </Button>
          )}
          {busy && operation.variables !== 'Disconnect' && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => pending.current?.abort()}
            >
              {t('cancel')}
            </Button>
          )}
        </div>
        {busy && operation.variables === 'Connect' && (
          <p role="status">{t('driveBackupAuthorizing')}</p>
        )}
        {busy && operation.variables === 'Backup' && (
          <p role="status">{t('driveBackupUploading')}</p>
        )}
        {operation.data && (
          <p role="status">
            {t('driveBackupDone')}{' '}
            <a href={operation.data.url}>{operation.data.name}</a>
          </p>
        )}
        {(operation.isError || connection.isError) && (
          <p role="alert" className="inline-edit-error">
            {operation.error?.message ?? connection.error?.message}
          </p>
        )}
      </div>
      {restoring && (
        <DriveRestoreDialog open={restoring} onOpenChange={setRestoring} />
      )}
    </section>
  )
}
