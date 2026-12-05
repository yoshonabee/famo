import { useEffect, useId, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { SyncConflictsDialog } from '@/components/sync-conflicts-dialog'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import {
  isDesktop,
  openSyncConflictsEvent,
  openSyncConflictsInMainWindow,
  syncConflictsParam,
} from '@/lib/desktop'
import { useLanguage } from '@/lib/i18n'
import { syncConflictsKey, useSyncConflicts } from '@/lib/sync-conflicts'
import { requestDesktopSync, useSyncStatus } from '@/lib/sync-status'

const labels = {
  pending: 'syncStatusSyncing',
  syncing: 'syncStatusSyncing',
  offline: 'syncStatusOffline',
  synced: 'syncStatusSynced',
  error: 'syncStatusError',
  conflict: 'syncStatusConflict',
} as const

const colors = {
  pending: 'bg-amber-500',
  syncing: 'bg-amber-500',
  offline: 'bg-slate-500',
  synced: 'bg-emerald-500',
  error: 'bg-red-500',
  conflict: 'bg-red-500',
} as const

function LastSynced({
  timestamp,
  openedAt,
}: {
  timestamp: string
  openedAt: number
}) {
  const { locale, t } = useLanguage()
  const seconds = Math.floor((openedAt - Date.parse(timestamp)) / 1000)
  const format = new Intl.RelativeTimeFormat(locale)
  let ago = t('syncJustNow')
  if (seconds >= 86_400)
    ago = format.format(-Math.floor(seconds / 86_400), 'day')
  else if (seconds >= 3600)
    ago = format.format(-Math.floor(seconds / 3600), 'hour')
  else if (seconds >= 60)
    ago = format.format(-Math.floor(seconds / 60), 'minute')
  else if (seconds >= 5)
    ago =
      locale === 'zh-TW' ? `${seconds} 秒前` : format.format(-seconds, 'second')

  return <time dateTime={timestamp}>{t('syncLastSuccessfulAt', ago)}</time>
}

const rejectionMessages = {
  limit_exceeded: 'syncRejectedLimit',
  quota_exceeded: 'syncRejectedQuota',
} as const

function rejectionMessage(code: string) {
  return code in rejectionMessages
    ? rejectionMessages[code as keyof typeof rejectionMessages]
    : 'syncRejectedOther'
}

// Opening the review from the address works in the browser preview of the
// menu bar panel. Read it once so a reload does not reopen the dialog.
const openConflictsAtStart = new URLSearchParams(window.location.search).has(
  syncConflictsParam,
)
let startConflictsHandled = false

export function SyncStatusIndicator({
  menuBar = false,
}: {
  /** The panel hands conflict review to the main window. */
  menuBar?: boolean
}) {
  const { locale, t } = useLanguage()
  const client = useQueryClient()
  const descriptionId = useId()
  const detailsId = useId()
  const [preview, setPreview] = useState<{
    openedAt: number
    timestamp: string | null
  } | null>(null)
  const [conflictsOpen, setConflictsOpen] = useState(() => {
    if (menuBar || !openConflictsAtStart || startConflictsHandled) return false
    startConflictsHandled = true
    const url = new URL(window.location.href)
    url.searchParams.delete(syncConflictsParam)
    window.history.replaceState(window.history.state, '', url)
    return true
  })
  useEffect(() => {
    if (menuBar) return
    const open = () => setConflictsOpen(true)
    window.addEventListener(openSyncConflictsEvent, open)
    return () => window.removeEventListener(openSyncConflictsEvent, open)
  }, [menuBar])
  const details = useSyncStatus()
  const {
    last_successful_at,
    unsynced_count,
    rejection_codes = [],
    last_resync,
  } = details
  const rejections = [...new Set(rejection_codes.map(rejectionMessage))]
  // The desktop pushes status events; the local web polls for conflicts.
  const conflicts = useSyncConflicts(!isDesktop())
  const desktopConflicts = details.conflict_count ?? 0
  useEffect(() => {
    if (isDesktop())
      void client.invalidateQueries({ queryKey: syncConflictsKey })
  }, [client, details.status, desktopConflicts])
  const conflictCount = conflicts.data?.count ?? desktopConflicts
  const hasConflicts = conflictCount > 0
  // A local server without a sync runner still shows stored conflicts.
  const status =
    hasConflicts && details.status !== 'offline' ? 'conflict' : details.status
  const conflictsDialog = (
    <Dialog open={conflictsOpen} onOpenChange={setConflictsOpen}>
      {conflictsOpen && <SyncConflictsDialog />}
    </Dialog>
  )
  // Both branches keep the dialog in the same position, so it stays open
  // with its state after the last conflict is resolved.
  if (status === 'disabled')
    return (
      <>
        {null}
        {conflictsDialog}
      </>
    )

  const label = t(labels[status])
  function showDetails() {
    const openedAt = Date.now()
    setPreview(
      (current) => current ?? { openedAt, timestamp: last_successful_at },
    )
  }

  function refresh() {
    if (hasConflicts || status === 'conflict') {
      setPreview(null)
      if (menuBar)
        void openSyncConflictsInMainWindow().catch((error: unknown) =>
          console.error('Could not open sync conflicts', error),
        )
      else setConflictsOpen(true)
      return
    }
    if (isDesktop()) {
      void requestDesktopSync().catch((error: unknown) => {
        console.error('Could not request desktop sync', error)
      })
      return
    }
    void client.invalidateQueries({
      predicate: ({ queryKey: [key] }) =>
        key === 'tasks' || key === 'projects' || key === 'boards',
    })
  }

  return (
    <>
      <div
        className="sync-status-indicator"
        onPointerLeave={(event) => {
          if (event.pointerType !== 'touch') setPreview(null)
        }}
        onKeyDown={(event) => {
          if (event.key === 'Escape' && preview) {
            event.stopPropagation()
            setPreview(null)
          }
        }}
      >
        <Button
          type="button"
          size="icon"
          variant="ghost"
          className={hasConflicts ? 'h-8 w-auto gap-1 px-1.5' : 'size-8'}
          aria-label={
            hasConflicts ? t('syncConflictsOpen', conflictCount) : t('syncNow')
          }
          aria-haspopup={hasConflicts && !menuBar ? 'dialog' : undefined}
          aria-describedby={preview ? detailsId : descriptionId}
          data-sync-status={status}
          onPointerEnter={(event) => {
            if (event.pointerType !== 'touch') showDetails()
          }}
          onPointerUp={(event) => {
            if (event.pointerType !== 'touch') return
            if (preview) setPreview(null)
            else showDetails()
          }}
          onFocus={(event) => {
            if (event.currentTarget.matches(':focus-visible')) showDetails()
          }}
          onBlur={() => setPreview(null)}
          onClick={refresh}
        >
          <span
            className={`size-2 rounded-full ${colors[status]}`}
            aria-hidden="true"
          />
          {hasConflicts && (
            <span className="sync-conflict-count" aria-hidden="true">
              {conflictCount}
            </span>
          )}
        </Button>
        {preview && (
          <div className="sync-status-details" id={detailsId} role="tooltip">
            <div>{label}</div>
            <div>
              {preview.timestamp ? (
                <LastSynced
                  timestamp={preview.timestamp}
                  openedAt={preview.openedAt}
                />
              ) : (
                t('syncNotYetSuccessful')
              )}
            </div>
            <div>{t('syncUnsyncedCount', unsynced_count)}</div>
            {hasConflicts && (
              <div>{t('syncConflictsCount', conflictCount)}</div>
            )}
            {rejections.map((key) => (
              <div key={key}>{t(key)}</div>
            ))}
            {last_resync && last_resync.moved_to_recently_deleted > 0 && (
              <div>
                {t(
                  'syncResyncMoved',
                  last_resync.moved_to_recently_deleted,
                  new Date(last_resync.finished_at).toLocaleString(locale),
                )}
              </div>
            )}
          </div>
        )}
        <span id={descriptionId} role="status" className="sr-only">
          {label}
        </span>
      </div>
      {conflictsDialog}
    </>
  )
}
