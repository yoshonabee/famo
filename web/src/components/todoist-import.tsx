import { Trigger as DialogTrigger } from '@radix-ui/react-dialog'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Upload, X } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { request, type Project } from '@/lib/api'
import { notifyTasksChanged } from '@/lib/desktop'
import { useLanguage } from '@/lib/i18n'
import {
  maxImportFileMiB,
  maxImportFiles,
  sourceErrorText,
  warningText,
  type ImportReport,
  type ImportTarget,
} from '@/lib/todoist-import'

type Sections = 'description' | 'prefix' | 'skip'
type TargetMode = ImportTarget['mode']
type PickedFile = { name: string; size: number; file: File }

const maxBytes = maxImportFileMiB << 20

export function TodoistImport({ projects }: { projects: Project[] }) {
  const { t, locale, errorText } = useLanguage()
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [files, setFiles] = useState<PickedFile[]>([])
  const [fileError, setFileError] = useState('')
  const [mode, setMode] = useState<TargetMode>('file')
  const [projectId, setProjectId] = useState('')
  const [newName, setNewName] = useState('')
  const [sections, setSections] = useState<Sections>('description')
  const [report, setReport] = useState<ImportReport>()
  const [done, setDone] = useState<ImportReport>()
  const input = useRef<HTMLInputElement>(null)
  const id = useId()

  const target: ImportTarget | undefined =
    mode === 'file'
      ? { mode }
      : mode === 'existing'
        ? projectId
          ? { mode, project_id: projectId }
          : undefined
        : newName.trim()
          ? { mode, name: newName.trim() }
          : undefined

  async function send(path: 'preview' | 'commit') {
    const contents = await Promise.all(
      files.map(async ({ name, file }) => ({
        name,
        content: await file.text(),
      })),
    )
    return request<ImportReport>(`/import/${path}`, {
      source: 'todoist-csv',
      files: contents,
      target,
      sections,
      locale,
    })
  }
  const preview = useMutation({
    mutationFn: () => send('preview'),
    onSuccess: setReport,
  })
  const commit = useMutation({
    mutationFn: () => send('commit'),
    onSuccess: (result) => {
      setDone(result)
      setReport(undefined)
      void client.invalidateQueries({ queryKey: ['tasks'] })
      void client.invalidateQueries({ queryKey: ['projects'] })
      void notifyTasksChanged()
    },
  })
  const busy = preview.isPending || commit.isPending

  function reset() {
    setFiles([])
    setFileError('')
    setMode('file')
    setProjectId('')
    setNewName('')
    setSections('description')
    setReport(undefined)
    setDone(undefined)
    preview.reset()
    commit.reset()
  }
  function addFiles(list: FileList | null) {
    if (!list) return
    const merged = [...files]
    for (const file of Array.from(list)) {
      if (!merged.some((f) => f.name === file.name && f.size === file.size)) {
        merged.push({ name: file.name, size: file.size, file })
      }
    }
    if (input.current) input.current.value = ''
    if (merged.length > maxImportFiles) {
      setFileError(t('importTooManyFiles', maxImportFiles))
      return
    }
    const tooLarge = merged.find((f) => f.size > maxBytes)
    setFileError(
      tooLarge
        ? `${tooLarge.name}: ${t('importErrorTooLarge', maxImportFileMiB)}`
        : '',
    )
    setFiles(merged)
    setReport(undefined)
    preview.reset()
  }
  function removeFile(index: number) {
    const rest = files.filter((_, i) => i !== index)
    setFiles(rest)
    setFileError(
      rest.some((f) => f.size > maxBytes)
        ? t('importErrorTooLarge', maxImportFileMiB)
        : '',
    )
    setReport(undefined)
    preview.reset()
  }

  const hasFileError = report?.sources.some((s) => s.error) ?? false
  const canPreview =
    files.length > 0 && !fileError && target !== undefined && !busy
  const error = preview.error ?? commit.error

  return (
    <div className="preferences-card">
      <h4>{t('importFromTodoist')}</h4>
      <p id={`${id}-description`} className="preferences-description">
        {t('importTodoistCardDescription')}
      </p>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (busy) return
          if (next) reset()
          setOpen(next)
        }}
      >
        <DialogTrigger asChild>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="justify-self-start"
            aria-describedby={`${id}-description`}
          >
            <Upload aria-hidden="true" />
            {t('importFromTodoist')}
          </Button>
        </DialogTrigger>
        <DialogContent className="todoist-import max-w-3xl">
          <DialogTitle className="dialog-title">
            {t('importFromTodoist')}
          </DialogTitle>
          <DialogDescription className="preferences-description">
            {t('importDialogDescription')}
          </DialogDescription>

          {done ? (
            <div className="todoist-import-body" aria-busy={false}>
              <h3 className="todoist-import-heading">{t('importDone')}</h3>
              <div role="status" className="grid gap-1 text-sm">
                <p>{t('importResult', done.new, done.duplicates)}</p>
                {done.projects.some((p) => p.created) && (
                  <p>
                    {t(
                      'importProjectsCreated',
                      done.projects
                        .filter((p) => p.created)
                        .map((p) => p.name)
                        .join(', '),
                    )}
                  </p>
                )}
                {done.warning_count > 0 && (
                  <p>{t('importWarnings', done.warning_count)}</p>
                )}
              </div>
              <div className="flex justify-end">
                <Button type="button" onClick={() => setOpen(false)}>
                  {t('importDoneButton')}
                </Button>
              </div>
            </div>
          ) : report ? (
            <div className="todoist-import-body" aria-busy={busy}>
              <h3 className="todoist-import-heading">
                {t('importPreviewHeading')}
              </h3>
              <p role="status" className="text-sm">
                {t('importTotals', report.new, report.duplicates)}
              </p>
              <table className="todoist-import-table">
                <caption className="sr-only">{t('importFilesHeading')}</caption>
                <thead>
                  <tr>
                    <th scope="col">{t('importColFile')}</th>
                    <th scope="col">{t('importColProject')}</th>
                    <th scope="col">{t('importColTasks')}</th>
                    <th scope="col">{t('importColWarnings')}</th>
                  </tr>
                </thead>
                <tbody>
                  {report.sources.map((source) => {
                    const project = report.projects.find(
                      (p) => p.name === source.project,
                    )
                    return (
                      <tr key={source.name}>
                        <th scope="row">{source.name}</th>
                        {source.error ? (
                          <td colSpan={3} role="alert">
                            {sourceErrorText(t, source.error)}
                          </td>
                        ) : (
                          <>
                            <td>
                              {report.projects.length === 1
                                ? report.projects[0].name
                                : source.project}
                              {project?.created && (
                                <span className="todoist-import-note">
                                  {t('importProjectCreated', project.name)}
                                </span>
                              )}
                            </td>
                            <td>{source.stats.tasks}</td>
                            <td>{source.warnings}</td>
                          </>
                        )}
                      </tr>
                    )
                  })}
                </tbody>
              </table>
              {report.projects.length === 1 && report.projects[0].created && (
                <p className="todoist-import-note">
                  {t('importProjectCreated', report.projects[0].name)}
                </p>
              )}
              {hasFileError && <p className="text-sm">{t('importFixFiles')}</p>}

              {report.warning_count > 0 && (
                <details className="todoist-import-warnings">
                  <summary>{t('importWarnings', report.warning_count)}</summary>
                  <ul>
                    {report.warnings.map((warning, index) => (
                      <li key={index}>
                        <strong>
                          {warning.file}
                          {warning.row
                            ? ` (${t('importRow', warning.row)})`
                            : ''}
                        </strong>
                        : {warningText(t, warning)}
                      </li>
                    ))}
                  </ul>
                  {report.warning_count > report.warnings.length && (
                    <p>
                      {t('importWarningsTruncated', report.warnings.length)}
                    </p>
                  )}
                </details>
              )}

              {report.sample.length > 0 && (
                <>
                  <table className="todoist-import-table">
                    <caption>{t('importSample', report.sample.length)}</caption>
                    <thead>
                      <tr>
                        <th scope="col">{t('importColTitle')}</th>
                        <th scope="col">{t('importColDate')}</th>
                        <th scope="col">{t('importColDetails')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {report.sample.map((task, index) => (
                        <tr key={index}>
                          <th scope="row">
                            {task.title}
                            {task.duplicate && (
                              <span className="todoist-import-note">
                                {t('importAlreadyImported')}
                              </span>
                            )}
                          </th>
                          <td>{task.scheduled_date}</td>
                          <td>
                            <div className="todoist-import-description">
                              {task.description}
                            </div>
                            {task.links.length > 0 && (
                              <span className="todoist-import-note">
                                {t('importLinkCount', task.links.length)}
                              </span>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </>
              )}
              {error && (
                <p className="inline-edit-error" role="alert">
                  {errorText(error)}
                </p>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => {
                    setReport(undefined)
                    commit.reset()
                  }}
                >
                  {t('importBack')}
                </Button>
                <Button
                  type="button"
                  disabled={busy || hasFileError || report.new === 0}
                  onClick={() => commit.mutate()}
                >
                  {commit.isPending
                    ? t('importing')
                    : report.new === 0
                      ? t('importNothingNew')
                      : t('importConfirm', report.new)}
                </Button>
              </div>
            </div>
          ) : (
            <form
              className="todoist-import-body"
              aria-busy={busy}
              onSubmit={(event) => {
                event.preventDefault()
                if (canPreview) preview.mutate()
              }}
            >
              <div className="grid gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-describedby={`${id}-files-hint`}
                    onClick={() => input.current?.click()}
                  >
                    {t('importChooseFiles')}
                  </Button>
                  <input
                    ref={input}
                    type="file"
                    accept=".csv,text/csv"
                    multiple
                    className="sr-only"
                    tabIndex={-1}
                    aria-hidden="true"
                    data-testid="todoist-files"
                    onChange={(event) => addFiles(event.target.files)}
                  />
                  <span
                    id={`${id}-files-hint`}
                    className="preferences-description m-0"
                  >
                    {t('importFilesHint', maxImportFiles, maxImportFileMiB)}
                  </span>
                </div>
                <ul
                  aria-label={t('importFiles')}
                  className="todoist-import-files"
                >
                  {files.length === 0 && (
                    <li className="text-muted-foreground">
                      {t('importNoFiles')}
                    </li>
                  )}
                  {files.map((file, index) => (
                    <li key={`${file.name}-${file.size}`}>
                      <span>{file.name}</span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        aria-label={t('importRemoveFile', file.name)}
                        disabled={busy}
                        onClick={() => removeFile(index)}
                      >
                        <X aria-hidden="true" />
                      </Button>
                    </li>
                  ))}
                </ul>
                {fileError && (
                  <p className="inline-edit-error" role="alert">
                    {fileError}
                  </p>
                )}
              </div>

              <fieldset className="todoist-import-fieldset">
                <legend>{t('importTargetProject')}</legend>
                <label>
                  <input
                    type="radio"
                    name={`${id}-target`}
                    checked={mode === 'file'}
                    onChange={() => setMode('file')}
                  />
                  {t('importTargetFile')}
                </label>
                <label>
                  <input
                    type="radio"
                    name={`${id}-target`}
                    checked={mode === 'existing'}
                    disabled={projects.length === 0}
                    onChange={() => setMode('existing')}
                  />
                  {t('importTargetExisting')}
                </label>
                {mode === 'existing' && (
                  <label className="field todoist-import-indent">
                    <span className="sr-only">{t('importTargetExisting')}</span>
                    <select
                      value={projectId}
                      onChange={(event) => setProjectId(event.target.value)}
                    >
                      <option value="">{t('chooseProject')}</option>
                      {projects.map((project) => (
                        <option key={project.id} value={project.id}>
                          {project.name}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
                <label>
                  <input
                    type="radio"
                    name={`${id}-target`}
                    checked={mode === 'new'}
                    onChange={() => setMode('new')}
                  />
                  {t('importTargetNew')}
                </label>
                {mode === 'new' && (
                  <label className="field todoist-import-indent">
                    <span className="sr-only">{t('importNewProjectName')}</span>
                    <input
                      type="text"
                      maxLength={80}
                      value={newName}
                      placeholder={t('importNewProjectName')}
                      onChange={(event) => setNewName(event.target.value)}
                    />
                  </label>
                )}
              </fieldset>

              <label className="field">
                <span>{t('importSections')}</span>
                <select
                  value={sections}
                  onChange={(event) =>
                    setSections(event.target.value as Sections)
                  }
                >
                  <option value="description">
                    {t('importSectionsDescription')}
                  </option>
                  <option value="prefix">{t('importSectionsPrefix')}</option>
                  <option value="skip">{t('importSectionsSkip')}</option>
                </select>
              </label>

              {error && (
                <p className="inline-edit-error" role="alert">
                  {errorText(error)}
                </p>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => setOpen(false)}
                >
                  {t('cancel')}
                </Button>
                <Button type="submit" disabled={!canPreview}>
                  {preview.isPending
                    ? t('importPreviewing')
                    : t('importPreview')}
                </Button>
              </div>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </div>
  )
}
