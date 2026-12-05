import type { Translator } from '@/lib/i18n'

export const maxImportFiles = 10
export const maxImportFileMiB = 1

export type ImportTarget =
  | { mode: 'file' }
  | { mode: 'existing'; project_id: string }
  | { mode: 'new'; name: string }

export type ImportWarning = {
  file: string
  row?: number
  code: string
  detail?: string
}
export type ImportSourceError = { code: string; detail?: string }
export type ImportReport = {
  committed: boolean
  sources: {
    name: string
    project: string
    stats: { tasks: number }
    warnings: number
    error?: ImportSourceError
  }[]
  projects: { id: string; name: string; created: boolean; tasks: number }[]
  total: number
  new: number
  duplicates: number
  sample: {
    source: string
    project: string
    title: string
    scheduled_date: string
    description: string
    links: string[]
    duplicate: boolean
  }[]
  warnings: ImportWarning[]
  warning_count: number
}

export function warningText(t: Translator, warning: ImportWarning) {
  const detail = warning.detail ?? ''
  switch (warning.code) {
    case 'malformed_row':
      return t('importWarningMalformed')
    case 'orphan_note':
      return t('importWarningOrphanNote', detail)
    case 'unknown_type':
      return t('importWarningUnknownType', detail)
    case 'empty_title':
      return t('importWarningEmptyTitle')
    case 'bad_indent':
      return t('importWarningBadIndent', detail)
    case 'bad_priority':
      return t('importWarningBadPriority', detail)
    case 'date_text':
      return t('importWarningDateText', detail)
    case 'title_truncated':
      return t('importWarningTitleTruncated', detail)
    case 'description_truncated':
      return t('importWarningDescriptionTruncated', detail)
    case 'links_truncated':
      return t('importWarningLinksTruncated', detail)
    case 'link_too_long':
      return t('importWarningLinkTooLong', detail)
    default:
      return warning.code
  }
}

export function sourceErrorText(t: Translator, error: ImportSourceError) {
  switch (error.code) {
    case 'not_todoist_csv':
      return t('importErrorNotTodoist')
    case 'not_utf8':
      return t('importErrorNotUtf8')
    case 'file_too_large':
      return t('importErrorTooLarge', error.detail ?? maxImportFileMiB)
    case 'too_many_rows':
      return t('importErrorTooManyRows', error.detail ?? '')
    case 'too_many_malformed':
      return t('importErrorTooManyMalformed')
    default:
      return t('importErrorUnknown')
  }
}
