import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import {
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import {
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { ApiError, request, type Project, type Task } from '@/lib/api'
import { isDesktop, notifyTasksChanged } from '@/lib/desktop'
import { useLanguage, type Translator } from '@/lib/i18n'
import { requestDesktopSync } from '@/lib/sync-status'
import {
  conflictFields,
  resolveAllConflicts,
  resolveCollectionConflict,
  resolveTaskConflict,
  syncConflictsKey,
  useSyncConflicts,
  type CollectionConflict,
  type CollectionContent,
  type ConflictField,
  type ConflictResult,
  type ConflictSide,
  type SyncConflicts,
  type TaskConflict,
} from '@/lib/sync-conflicts'

const fieldLabels = {
  title: 'syncConflictFieldTitle',
  notes: 'syncConflictFieldNotes',
  date: 'syncConflictFieldDate',
  project: 'syncConflictFieldProject',
  completed: 'syncConflictFieldCompleted',
  links: 'syncConflictFieldLinks',
} as const

type KnownProject = Pick<Project, 'id' | 'name' | 'color'>

function isStale(error: unknown) {
  return error instanceof ApiError && [404, 409].includes(error.status)
}

function afterResolution(client: QueryClient, result: ConflictResult) {
  client.setQueryData(syncConflictsKey, result)
  void client.invalidateQueries({
    predicate: ({ queryKey: [key] }) =>
      key === 'tasks' || key === 'projects' || key === 'boards',
  })
  void notifyTasksChanged()
  // The desktop sync runner also reacts to the write; this only shortens
  // the wait for the upload.
  if (isDesktop())
    void requestDesktopSync().catch((error: unknown) =>
      console.error('Could not request desktop sync', error),
    )
}

function TaskValue({
  task,
  field,
  projects,
}: {
  task: Task | null
  field: ConflictField
  projects: KnownProject[]
}) {
  const { t, locale } = useLanguage()
  if (!task) return <span className="sync-conflict-empty">—</span>
  switch (field) {
    case 'title':
      return <span className="sync-conflict-text">{task.title}</span>
    case 'notes':
      return task.description ? (
        <span className="sync-conflict-text sync-conflict-notes">
          {task.description}
        </span>
      ) : (
        <span className="sync-conflict-empty">{t('syncConflictNoNotes')}</span>
      )
    case 'date':
      return task.scheduled_date ? (
        <time dateTime={task.scheduled_date}>{task.scheduled_date}</time>
      ) : (
        <span className="sync-conflict-empty">{t('syncConflictNoDate')}</span>
      )
    case 'project': {
      if (!task.project_id)
        return (
          <span className="sync-conflict-empty">
            {t('syncConflictNoProject')}
          </span>
        )
      const project = projects.find(({ id }) => id === task.project_id)
      return project ? (
        <span className="sync-conflict-project">
          <span
            className="sync-conflict-swatch"
            style={{ background: project.color }}
            aria-hidden="true"
          />
          {project.name}
        </span>
      ) : (
        <span className="sync-conflict-empty">
          {t('syncConflictProjectNotSynced')}
        </span>
      )
    }
    case 'completed':
      return task.completed_at ? (
        <span>
          {t(
            'syncConflictCompletedAt',
            new Intl.DateTimeFormat(locale, {
              dateStyle: 'medium',
              timeStyle: 'short',
            }).format(new Date(task.completed_at)),
          )}
        </span>
      ) : (
        <span>{t('syncConflictOpenTask')}</span>
      )
    case 'links':
      return task.links.length ? (
        <ul className="sync-conflict-links">
          {task.links.map((link, index) => (
            <li key={`${index}-${link.url}`}>{link.url}</li>
          ))}
        </ul>
      ) : (
        <span className="sync-conflict-empty">{t('syncConflictNoLinks')}</span>
      )
  }
}

function existence(task: Task | null, t: Translator) {
  if (!task) return t('syncConflictMissing')
  return task.deleted_at ? t('syncConflictDeleted') : t('syncConflictActive')
}

function summary(conflict: TaskConflict, t: Translator) {
  switch (conflict.kind) {
    case 'local_deleted':
      return t('syncConflictLocalDeleted')
    case 'remote_deleted':
      return t('syncConflictRemoteDeleted')
    case 'remote_missing':
      return t('syncConflictRemoteMissing')
    default:
      return t(
        'syncConflictEdited',
        conflict.fields.map((field) => t(fieldLabels[field])).join(', '),
      )
  }
}

function choiceLabels(conflict: TaskConflict, t: Translator) {
  switch (conflict.kind) {
    case 'local_deleted':
      return [t('syncConflictKeepDeleted'), t('syncConflictRestoreTheirs')]
    case 'remote_deleted':
      return [t('syncConflictKeepMyEdit'), t('syncConflictAcceptDeletion')]
    case 'remote_missing':
      return [t('syncConflictUploadMine'), t('syncConflictRemoveHere')]
    default:
      return [t('syncConflictKeepMine'), t('syncConflictKeepTheirs')]
  }
}

function DiffRow({
  label,
  differs,
  local,
  remote,
  choice,
}: {
  label: string
  differs: boolean
  local: ReactNode
  remote: ReactNode
  choice?: {
    name: string
    value: ConflictSide
    onChange: (side: ConflictSide) => void
    mineLabel: string
    theirsLabel: string
  }
}) {
  const { t } = useLanguage()
  const cell = (side: ConflictSide, content: ReactNode, ariaLabel?: string) =>
    choice ? (
      <td data-chosen={choice.value === side || undefined}>
        <label className="sync-conflict-choice">
          <input
            type="radio"
            name={choice.name}
            value={side}
            checked={choice.value === side}
            onChange={() => choice.onChange(side)}
            aria-label={ariaLabel}
          />
          <span>{content}</span>
        </label>
      </td>
    ) : (
      <td>{content}</td>
    )
  return (
    <tr data-differs={differs || undefined}>
      <th scope="row">
        <span>{label}</span>
        {differs && (
          <span className="sync-conflict-differs">
            {t('syncConflictDiffers')}
          </span>
        )}
      </th>
      {cell('local', local, choice?.mineLabel)}
      {cell('remote', remote, choice?.theirsLabel)}
    </tr>
  )
}

function TaskConflictCard({
  conflict,
  projects,
  headingRef,
  onResolved,
  onStale,
}: {
  conflict: TaskConflict
  projects: KnownProject[]
  headingRef: (element: HTMLHeadingElement | null) => void
  onResolved: (result: ConflictResult, message: string) => void
  onStale: () => void
}) {
  const { t, errorText } = useLanguage()
  const client = useQueryClient()
  const headingId = useId()
  const radioName = useId()
  const [merging, setMerging] = useState(false)
  const [selection, setSelection] = useState<
    Partial<Record<ConflictField, ConflictSide>>
  >({})
  const resolve = useMutation({
    mutationFn: ({
      choice,
      fields,
    }: {
      choice: ConflictSide | 'merge'
      fields?: Partial<Record<ConflictField, ConflictSide>>
    }) => resolveTaskConflict(conflict, choice, fields),
    onSuccess: (result) => onResolved(result, t('syncConflictResolved')),
    onError: (error) => {
      if (!isStale(error)) return
      onStale()
      void client.invalidateQueries({ queryKey: syncConflictsKey })
    },
  })
  const [keepMine, keepTheirs] = choiceLabels(conflict, t)
  const title = conflict.local.title || conflict.remote?.title || ''
  const deletion = conflict.kind !== 'edited'
  const canMerge = conflict.mergeable && conflict.fields.length > 1

  return (
    <section className="sync-conflict-card" aria-labelledby={headingId}>
      <h3
        id={headingId}
        ref={headingRef}
        tabIndex={-1}
        className="sync-conflict-heading"
      >
        {title}
      </h3>
      <p className="sync-conflict-summary" data-kind={conflict.kind}>
        {summary(conflict, t)}
      </p>
      <div className="sync-conflict-table-wrap">
        <table className="sync-conflict-table">
          <caption className="sr-only">{title}</caption>
          <thead>
            <tr>
              <th scope="col">{t('syncConflictField')}</th>
              <th scope="col">{t('syncConflictMine')}</th>
              <th scope="col">{t('syncConflictTheirs')}</th>
            </tr>
          </thead>
          <tbody>
            {deletion && (
              <DiffRow
                label={t('syncConflictFieldStatus')}
                differs
                local={existence(conflict.local, t)}
                remote={existence(conflict.remote, t)}
              />
            )}
            {conflictFields.map((field) => {
              const differs = conflict.fields.includes(field)
              const label = t(fieldLabels[field])
              return (
                <DiffRow
                  key={field}
                  label={label}
                  differs={differs}
                  local={
                    <TaskValue
                      task={conflict.local}
                      field={field}
                      projects={projects}
                    />
                  }
                  remote={
                    <TaskValue
                      task={conflict.remote}
                      field={field}
                      projects={projects}
                    />
                  }
                  choice={
                    merging && differs
                      ? {
                          name: `${radioName}-${field}`,
                          value: selection[field] ?? 'local',
                          onChange: (side) =>
                            setSelection((current) => ({
                              ...current,
                              [field]: side,
                            })),
                          mineLabel: t('syncConflictUseMine', label),
                          theirsLabel: t('syncConflictUseTheirs', label),
                        }
                      : undefined
                  }
                />
              )
            })}
          </tbody>
        </table>
      </div>
      {resolve.isError && (
        <p className="inline-edit-error mt-3" role="alert">
          {isStale(resolve.error)
            ? t('syncConflictStale')
            : errorText(resolve.error)}
        </p>
      )}
      <div className="sync-conflict-actions">
        {merging ? (
          <>
            <Button
              type="button"
              variant="outline"
              disabled={resolve.isPending}
              onClick={() => {
                setMerging(false)
                setSelection({})
              }}
            >
              {t('cancel')}
            </Button>
            <Button
              type="button"
              disabled={resolve.isPending}
              aria-describedby={headingId}
              onClick={() =>
                resolve.mutate({ choice: 'merge', fields: selection })
              }
            >
              {resolve.isPending
                ? t('syncConflictResolving')
                : t('syncConflictSaveMerge')}
            </Button>
          </>
        ) : (
          <>
            {canMerge && (
              <Button
                type="button"
                variant="ghost"
                disabled={resolve.isPending}
                aria-describedby={headingId}
                onClick={() => {
                  resolve.reset()
                  setMerging(true)
                }}
              >
                {t('syncConflictChoosePerField')}
              </Button>
            )}
            <Button
              type="button"
              variant="outline"
              disabled={resolve.isPending}
              aria-describedby={headingId}
              onClick={() => resolve.mutate({ choice: 'remote' })}
            >
              {keepTheirs}
            </Button>
            <Button
              type="button"
              disabled={resolve.isPending}
              aria-describedby={headingId}
              onClick={() => resolve.mutate({ choice: 'local' })}
            >
              {keepMine}
            </Button>
          </>
        )}
      </div>
    </section>
  )
}

function CollectionColumn({
  heading,
  content,
  other,
}: {
  heading: string
  content: CollectionContent
  other: CollectionContent
}) {
  const { t } = useLanguage()
  const marker = <T extends { id: string }>(item: T, items: T[]) => {
    const match = items.find(({ id }) => id === item.id)
    if (!match) return t('syncConflictOnlyHere')
    return JSON.stringify(match) === JSON.stringify(item)
      ? null
      : t('syncConflictChanged')
  }
  return (
    <div className="sync-conflict-collection-column">
      <h4>{heading}</h4>
      <h5>{t('syncConflictProjects')}</h5>
      {content.projects.length ? (
        <ul>
          {content.projects.map((project) => {
            const note = marker(project, other.projects)
            return (
              <li key={project.id} data-differs={note ? true : undefined}>
                <span
                  className="sync-conflict-swatch"
                  style={{ background: project.color }}
                  aria-hidden="true"
                />
                <span>{project.name}</span>
                {note && <span className="sync-conflict-differs">{note}</span>}
              </li>
            )
          })}
        </ul>
      ) : (
        <p className="sync-conflict-empty">{t('syncConflictNone')}</p>
      )}
      <h5>{t('syncConflictBoards')}</h5>
      {content.boards.length ? (
        <ul>
          {content.boards.map((board) => {
            const note = marker(board, other.boards)
            return (
              <li key={board.id} data-differs={note ? true : undefined}>
                <span>{board.name}</span>
                <span className="sync-conflict-meta">
                  {t('syncConflictBoardProjects', board.project_ids.length)}
                </span>
                {note && <span className="sync-conflict-differs">{note}</span>}
              </li>
            )
          })}
        </ul>
      ) : (
        <p className="sync-conflict-empty">{t('syncConflictNone')}</p>
      )}
    </div>
  )
}

function CollectionConflictCard({
  conflict,
  headingRef,
  onResolved,
  onStale,
}: {
  conflict: CollectionConflict
  headingRef: (element: HTMLHeadingElement | null) => void
  onResolved: (result: ConflictResult, message: string) => void
  onStale: () => void
}) {
  const { t, errorText } = useLanguage()
  const client = useQueryClient()
  const headingId = useId()
  const resolve = useMutation({
    mutationFn: (choice: ConflictSide) =>
      resolveCollectionConflict(conflict, choice),
    onSuccess: (result) => onResolved(result, t('syncConflictResolved')),
    onError: (error) => {
      if (!isStale(error)) return
      onStale()
      void client.invalidateQueries({ queryKey: syncConflictsKey })
    },
  })
  return (
    <section className="sync-conflict-card" aria-labelledby={headingId}>
      <h3
        id={headingId}
        ref={headingRef}
        tabIndex={-1}
        className="sync-conflict-heading"
      >
        {t('syncConflictCollectionsTitle')}
      </h3>
      <p className="sync-conflict-summary">
        {t('syncConflictCollectionsDescription')}
      </p>
      <div className="sync-conflict-collections">
        <CollectionColumn
          heading={t('syncConflictMine')}
          content={conflict.local}
          other={conflict.remote}
        />
        <CollectionColumn
          heading={t('syncConflictTheirs')}
          content={conflict.remote}
          other={conflict.local}
        />
      </div>
      {resolve.isError && (
        <p className="inline-edit-error mt-3" role="alert">
          {isStale(resolve.error)
            ? t('syncConflictStale')
            : errorText(resolve.error)}
        </p>
      )}
      <div className="sync-conflict-actions">
        <Button
          type="button"
          variant="outline"
          disabled={resolve.isPending}
          aria-describedby={headingId}
          onClick={() => resolve.mutate('remote')}
        >
          {t('syncConflictKeepTheirs')}
        </Button>
        <Button
          type="button"
          disabled={resolve.isPending}
          aria-describedby={headingId}
          onClick={() => resolve.mutate('local')}
        >
          {t('syncConflictKeepMine')}
        </Button>
      </div>
    </section>
  )
}

export function SyncConflictsDialog() {
  const { t, errorText } = useLanguage()
  const client = useQueryClient()
  const conflicts = useSyncConflicts(true)
  const projects = useQuery({
    queryKey: ['projects'],
    queryFn: ({ signal }) => request<Project[]>('/projects', undefined, signal),
  })
  const [announcement, setAnnouncement] = useState('')
  const confirmId = useId()
  const headings = useRef(new Map<string, HTMLHeadingElement>())
  const titleRef = useRef<HTMLHeadingElement>(null)
  const focusAfter = useRef<number | null>(null)
  // Resolving everything asks first. The confirmation keeps the list the
  // person reviewed, so its count and versions match what is sent.
  const [confirming, setConfirming] = useState<{
    choice: ConflictSide
    conflicts: SyncConflicts
  } | null>(null)
  const bulkButtons = useRef(new Map<ConflictSide, HTMLButtonElement>())
  const cancelConfirm = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (confirming) cancelConfirm.current?.focus()
  }, [confirming])
  function stopConfirming() {
    const choice = confirming?.choice
    setConfirming(null)
    if (choice)
      requestAnimationFrame(() => bulkButtons.current.get(choice)?.focus())
  }
  const resolveAll = useMutation({
    mutationFn: (pending: { choice: ConflictSide; conflicts: SyncConflicts }) =>
      resolveAllConflicts(pending.conflicts, pending.choice),
    onSuccess: (result) => {
      setConfirming(null)
      afterResolution(client, result)
      focusAfter.current = 0
      setAnnouncement(
        result.failures.length
          ? t('syncConflictsPartial', result.failures.length)
          : t('syncConflictsAllResolved'),
      )
    },
  })
  const data = conflicts.data
  const knownProjects: KnownProject[] = [...(projects.data ?? [])]
  for (const project of data?.collections?.remote.projects ?? [])
    if (!knownProjects.some(({ id }) => id === project.id))
      knownProjects.push(project)
  const order = [
    ...(data?.collections ? ['collections'] : []),
    ...(data?.tasks.map(({ task_id }) => `task:${task_id}`) ?? []),
  ]

  // Keep focus inside the dialog after a card disappears: move it to the
  // card that took its place, or to the title when the list is empty.
  useEffect(() => {
    if (focusAfter.current === null) return
    const index = Math.min(focusAfter.current, order.length - 1)
    focusAfter.current = null
    const next = index >= 0 ? headings.current.get(order[index]) : null
    ;(next ?? titleRef.current)?.focus()
  })

  function resolved(key: string) {
    return (result: ConflictResult, message: string) => {
      focusAfter.current = Math.max(order.indexOf(key), 0)
      afterResolution(client, result)
      setAnnouncement(message)
    }
  }
  function headingRef(key: string) {
    return (element: HTMLHeadingElement | null) => {
      if (element) headings.current.set(key, element)
      else headings.current.delete(key)
    }
  }

  return (
    <DialogContent
      className="sync-conflicts-dialog max-w-4xl"
      onEscapeKeyDown={(event) => {
        if (!confirming || resolveAll.isPending) return
        event.preventDefault()
        stopConfirming()
      }}
      onOpenAutoFocus={(event) => {
        event.preventDefault()
        titleRef.current?.focus()
      }}
    >
      <DialogTitle className="dialog-title" ref={titleRef} tabIndex={-1}>
        {t('syncConflictsTitle')}
      </DialogTitle>
      <DialogDescription className="preferences-description">
        {t('syncConflictsDescription')}
      </DialogDescription>
      <p role="status" className="sync-conflicts-announcement">
        {announcement}
      </p>
      {conflicts.isPending ? (
        <p className="sync-conflict-empty">{t('syncConflictsLoading')}</p>
      ) : conflicts.isError ? (
        <div role="alert" className="inline-edit-error">
          {t('syncConflictsLoadFailed', errorText(conflicts.error))}
          <Button
            type="button"
            variant="outline"
            className="ml-2"
            onClick={() => void conflicts.refetch()}
          >
            {t('retry')}
          </Button>
        </div>
      ) : !data?.count ? (
        <p className="sync-conflicts-empty">{t('syncConflictsEmpty')}</p>
      ) : (
        <>
          {data.count > 1 && (
            <div
              className="sync-conflicts-bulk"
              role="group"
              aria-label={t('syncConflictsResolveAll')}
            >
              {confirming ? (
                <>
                  <span id={confirmId} className="sync-conflicts-confirm">
                    {confirming.choice === 'local'
                      ? t(
                          'syncConflictsConfirmMine',
                          confirming.conflicts.count,
                        )
                      : t(
                          'syncConflictsConfirmTheirs',
                          confirming.conflicts.count,
                        )}
                  </span>
                  <div className="sync-conflict-actions">
                    <Button
                      ref={cancelConfirm}
                      type="button"
                      variant="outline"
                      disabled={resolveAll.isPending}
                      onClick={stopConfirming}
                    >
                      {t('cancel')}
                    </Button>
                    <Button
                      type="button"
                      aria-describedby={confirmId}
                      disabled={resolveAll.isPending}
                      onClick={() => resolveAll.mutate(confirming)}
                    >
                      {resolveAll.isPending
                        ? t('syncConflictResolving')
                        : t('syncConflictsConfirm')}
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  <span>{t('syncConflictsResolveAllDescription')}</span>
                  <div className="sync-conflict-actions">
                    {(['remote', 'local'] as const).map((choice) => (
                      <Button
                        key={choice}
                        ref={(element) => {
                          if (element) bulkButtons.current.set(choice, element)
                          else bulkButtons.current.delete(choice)
                        }}
                        type="button"
                        variant="outline"
                        onClick={() => {
                          resolveAll.reset()
                          setConfirming({ choice, conflicts: data })
                        }}
                      >
                        {choice === 'local'
                          ? t('syncConflictsKeepAllMine')
                          : t('syncConflictsKeepAllTheirs')}
                      </Button>
                    ))}
                  </div>
                </>
              )}
              {resolveAll.isError && (
                <p className="inline-edit-error" role="alert">
                  {errorText(resolveAll.error)}
                </p>
              )}
            </div>
          )}
          <div className="sync-conflict-list">
            {data.collections && (
              <CollectionConflictCard
                key={`collections-${data.collections.local_token}-${data.collections.remote_version}`}
                conflict={data.collections}
                headingRef={headingRef('collections')}
                onResolved={resolved('collections')}
                onStale={() => setAnnouncement(t('syncConflictStale'))}
              />
            )}
            {data.tasks.map((conflict) => (
              <TaskConflictCard
                key={`${conflict.task_id}-${conflict.local_version}-${conflict.remote_version}`}
                conflict={conflict}
                projects={knownProjects}
                headingRef={headingRef(`task:${conflict.task_id}`)}
                onResolved={resolved(`task:${conflict.task_id}`)}
                onStale={() => setAnnouncement(t('syncConflictStale'))}
              />
            ))}
          </div>
        </>
      )}
    </DialogContent>
  )
}
