import { useEffect, useState } from 'react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { signInRequiredEvent } from '@/lib/api'
import { useLanguage } from '@/lib/i18n'

// The command-line server asks the browser to sign in with the link it prints
// at startup. The desktop app's embedded interface never needs this.
export function SignInNotice() {
  const { t } = useLanguage()
  const [required, setRequired] = useState(false)
  useEffect(() => {
    const show = () => setRequired(true)
    window.addEventListener(signInRequiredEvent, show)
    return () => window.removeEventListener(signInRequiredEvent, show)
  }, [])
  if (!required) return null
  return (
    <Dialog open>
      <DialogContent
        className="max-w-md space-y-3"
        showCloseButton={false}
        onEscapeKeyDown={(event) => event.preventDefault()}
        onInteractOutside={(event) => event.preventDefault()}
      >
        <DialogTitle className="font-semibold">
          {t('signInRequired')}
        </DialogTitle>
        <DialogDescription className="text-muted-foreground">
          {t('signInRequiredDescription')}
        </DialogDescription>
        <div className="flex justify-end">
          <Button onClick={() => location.reload()}>{t('reloadWeb')}</Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}
