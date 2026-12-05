import { Trigger as DialogTrigger } from '@radix-ui/react-dialog'
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { exportData, type DataExportFormat } from '@/lib/desktop'
import { LocalizedError, useLanguage } from '@/lib/i18n'

export function DataExportPreferences() {
  const { t, errorText } = useLanguage()
  const [open, setOpen] = useState(false)
  const [format, setFormat] = useState<DataExportFormat>('json')
  const [includeDeleted, setIncludeDeleted] = useState(false)
  const [done, setDone] = useState(false)
  const save = useMutation({
    mutationFn: async () => {
      try {
        return await exportData(format, includeDeleted)
      } catch (error) {
        throw new LocalizedError((translate) =>
          translate('exportFailed', (error as Error).message),
        )
      }
    },
    onSuccess: (saved) => {
      setOpen(false)
      setDone(saved)
    },
  })

  return (
    <div className="preferences-card">
      <h4>{t('exportDataTitle')}</h4>
      <p id="data-export-description" className="preferences-description">
        {t('exportDataDescription')}
      </p>
      <Dialog
        open={open}
        onOpenChange={(nextOpen) => {
          if (save.isPending) return
          if (nextOpen) {
            save.reset()
            setDone(false)
          }
          setOpen(nextOpen)
        }}
      >
        <DialogTrigger asChild>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="justify-self-start"
            aria-describedby="data-export-description"
          >
            {t('exportData')}
          </Button>
        </DialogTrigger>
        <DialogContent className="max-w-md" showCloseButton={false}>
          <DialogTitle className="dialog-title">
            {t('exportDataTitle')}
          </DialogTitle>
          <DialogDescription className="preferences-description">
            {t('exportDataPrivacy')}
          </DialogDescription>
          <fieldset className="mt-4 grid gap-2 border-0 p-0">
            <legend className="mb-1 text-sm font-medium">
              {t('exportDataFormat')}
            </legend>
            {(
              [
                ['json', 'exportFormatJson'],
                ['csv', 'exportFormatCsv'],
              ] as const
            ).map(([value, label]) => (
              <label className="preferences-checkbox" key={value}>
                <input
                  type="radio"
                  name="data-export-format"
                  value={value}
                  checked={format === value}
                  onChange={() => setFormat(value)}
                />
                <span>{t(label)}</span>
              </label>
            ))}
          </fieldset>
          <label className="preferences-checkbox mt-4">
            <Checkbox
              checked={includeDeleted}
              onCheckedChange={(checked) => setIncludeDeleted(checked === true)}
            />
            <span>{t('exportIncludeDeleted')}</span>
          </label>
          {save.isError && (
            <p className="inline-edit-error mt-3" role="alert">
              {errorText(save.error)}
            </p>
          )}
          <div className="mt-5 flex flex-wrap justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              disabled={save.isPending}
              onClick={() => setOpen(false)}
            >
              {t('cancel')}
            </Button>
            <Button
              type="button"
              disabled={save.isPending}
              onClick={() => save.mutate()}
            >
              {save.isPending ? t('exportingData') : t('exportDataSubmit')}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
      {done && (
        <p role="status" className="text-sm text-muted-foreground">
          {t('dataExported')}
        </p>
      )}
    </div>
  )
}
