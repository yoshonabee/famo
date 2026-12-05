import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { request, type Connection } from '@/lib/api'
import { connectionsChangedEvent } from '@/lib/desktop'
import { useLanguage, type Translator } from '@/lib/i18n'

function scopeLabel(t: Translator, scope: string) {
  switch (scope) {
    case 'read':
      return t('scopeRead')
    case 'write':
      return t('scopeWrite')
    case 'complete':
      return t('scopeComplete')
    case 'workspace':
      return t('scopeWorkspace')
    default:
      return scope
  }
}

function dateLabel(value: string | null, locale: string) {
  return value
    ? new Date(value).toLocaleString(locale, {
        year: 'numeric',
        month: 'numeric',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      })
    : ''
}

function ConnectionRow({ connection }: { connection: Connection }) {
  const { t, locale, errorText } = useLanguage()
  const client = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const revoke = useMutation({
    mutationFn: () =>
      request<{ ok: boolean }>(
        `/agent/connections/${encodeURIComponent(connection.id)}/revoke`,
        {},
      ),
    onSettled: () =>
      client.invalidateQueries({ queryKey: ['agent-connections'] }),
  })
  const browser = connection.kind === 'browser'
  return (
    <li className="agent-connection">
      <div className="agent-connection-details">
        <strong>{browser ? t('browserSession') : connection.name}</strong>
        <span>
          {browser
            ? t('browserSessionScope')
            : connection.scopes
                .map((scope) => scopeLabel(t, scope))
                .join(t('listSeparator'))}
        </span>
        <span>
          {t('connectionCreated', dateLabel(connection.created_at, locale))}
          {' · '}
          {connection.last_used_at
            ? t(
                'connectionLastUsed',
                dateLabel(connection.last_used_at, locale),
              )
            : t('connectionNeverUsed')}
        </span>
        {revoke.isError && (
          <span role="alert" className="inline-edit-error">
            {errorText(revoke.error)}
          </span>
        )}
      </div>
      {confirming ? (
        <div className="agent-inline">
          <Button
            size="sm"
            variant="outline"
            className="agent-revoke-confirm"
            disabled={revoke.isPending}
            onClick={() => revoke.mutate()}
          >
            {t('confirmRevoke')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={revoke.isPending}
            onClick={() => setConfirming(false)}
          >
            {t('cancel')}
          </Button>
        </div>
      ) : (
        <Button
          size="sm"
          variant="outline"
          aria-label={t('revokeNamed', connection.name)}
          onClick={() => setConfirming(true)}
        >
          {t('revoke')}
        </Button>
      )}
    </li>
  )
}

export function AgentConnections() {
  const { t, errorText } = useLanguage()
  const client = useQueryClient()
  const connections = useQuery({
    queryKey: ['agent-connections'],
    queryFn: ({ signal }) =>
      request<Connection[]>('/agent/connections', undefined, signal),
    retry: false,
    // New connections appear once a client claims an approved request.
    refetchInterval: 5_000,
  })
  useEffect(() => {
    const refresh = () =>
      void client.invalidateQueries({ queryKey: ['agent-connections'] })
    window.addEventListener(connectionsChangedEvent, refresh)
    return () => window.removeEventListener(connectionsChangedEvent, refresh)
  }, [client])
  return (
    <section
      className="preferences-card"
      aria-labelledby="agent-connections-heading"
    >
      <h3 id="agent-connections-heading">{t('agentConnections')}</h3>
      <p className="preferences-description">
        {t('agentConnectionsDescription')}
      </p>
      {connections.isError ? (
        <div className="agent-inline">
          <p role="alert" className="inline-edit-error">
            {errorText(connections.error)}
          </p>
          <Button
            variant="outline"
            size="sm"
            onClick={() => void connections.refetch()}
          >
            {t('retry')}
          </Button>
        </div>
      ) : !connections.data ? (
        <p role="status">{t('loadingConnections')}</p>
      ) : connections.data.length === 0 ? (
        <p role="status">{t('noConnections')}</p>
      ) : (
        <ul className="agent-connections" aria-label={t('agentConnections')}>
          {connections.data.map((connection) => (
            <ConnectionRow key={connection.id} connection={connection} />
          ))}
        </ul>
      )}
    </section>
  )
}
