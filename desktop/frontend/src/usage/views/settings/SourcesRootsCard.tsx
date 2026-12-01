import { useId, useState } from 'react'
import { t } from '../../../i18n'
import { CLIENT_IDS, clientLabel, clientTone } from '../../clients'
import type { AgentClient, SourceRoot } from '../../types'
import { Card, Pill } from '../../ui'
import { ACTION, rootAction, type CardProps } from './actions'
import { Feedback, Switch } from './parts'

export function SourcesRootsCard(
  p: CardProps & { onInspectRoot: (root: SourceRoot) => void },
) {
  const { api, status, actions, apply, onInspectRoot } = p
  const selectId = useId()
  const [format, setFormat] = useState<AgentClient>('auto')
  const roots = status.roots ?? []
  const locked = actions.pending !== null
  const picking = actions.pending?.id === ACTION.pickRoot

  const pick = () =>
    actions.run('roots', ACTION.pickRoot, async () => {
      const next = await api.pickRoot(format)
      if (!next) return undefined
      apply(next)
      const added = next.roots?.at(-1)
      return t('settings.roots.added', { label: added?.label ?? '' })
    })

  const toggle = (root: SourceRoot, enabled: boolean) =>
    actions.run('roots', rootAction(root.id), async () => {
      const next = await api.setRootEnabled(root.id, enabled)
      apply(next)
      const updated = next.roots?.find((r) => r.id === root.id)
      if (updated && updated.enabled !== enabled) {
        return t('settings.roots.unchanged', { label: root.label })
      }
      return t(enabled ? 'settings.roots.enabled' : 'settings.roots.disabled', {
        label: root.label,
      })
    })

  const remove = (root: SourceRoot) =>
    actions.run('roots', rootAction(root.id), async () => {
      const next = await api.removeCustomRoot(root.id)
      apply(next)
      return t('settings.roots.removed', { label: root.label })
    })

  return (
    <Card
      title={t('settings.roots.title')}
      hint={t('settings.roots.hint')}
      className="u-span-12"
    >
      <Feedback actions={actions} scope="roots" />
      {roots.length > 0 && (
        <div className="u-table-wrap">
          <table className="u-table">
            <thead>
              <tr>
                <th scope="col">{t('settings.roots.col.client')}</th>
                <th scope="col">{t('settings.roots.col.folder')}</th>
                <th scope="col">{t('settings.roots.col.kind')}</th>
                <th scope="col">{t('settings.roots.col.exists')}</th>
                <th scope="col">{t('settings.roots.col.collect')}</th>
                <th scope="col">{t('settings.roots.col.actions')}</th>
              </tr>
            </thead>
            <tbody>
              {roots.map((root) => {
                const rowBusy = actions.pending?.id === rootAction(root.id)
                return (
                  <tr key={root.id}>
                    <td>
                      <Pill tone={clientTone(root.client)}>{clientLabel(root.client)}</Pill>
                    </td>
                    <td>
                      <code className="u-set-path">{root.label}</code>
                    </td>
                    <td>
                      <Pill tone="muted">
                        {t(
                          root.kind === 'custom'
                            ? 'settings.roots.kind.custom'
                            : 'settings.roots.kind.default',
                        )}
                      </Pill>
                    </td>
                    <td>
                      <Pill tone={root.exists ? 'good' : 'muted'}>
                        {t(root.exists ? 'settings.roots.exists.yes' : 'settings.roots.exists.no')}
                      </Pill>
                    </td>
                    <td>
                      <Switch
                        checked={root.enabled}
                        label={t('settings.roots.switch', { label: root.label })}
                        onText={t('settings.on')}
                        offText={t('settings.off')}
                        busy={rowBusy}
                        disabled={locked}
                        onChange={(next) => toggle(root, next)}
                      />
                    </td>
                    <td>
                      <span className="u-set-root-actions">
                        {root.enabled && (
                          <button
                            type="button"
                            className="u-sd-small"
                            disabled={locked}
                            onClick={() => onInspectRoot(root)}
                          >
                            {t('settings.roots.inspect')}
                          </button>
                        )}
                        {root.kind === 'custom' && (
                          <button
                            type="button"
                            className="u-sd-small"
                            disabled={locked}
                            onClick={() => remove(root)}
                          >
                            {t('settings.roots.remove')}
                          </button>
                        )}
                      </span>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <div className="u-set-root-picker">
        <span className="u-set-field">
          <label htmlFor={selectId}>{t('settings.roots.addLabel')}</label>
          <select
            id={selectId}
            value={format}
            disabled={locked}
            onChange={(e) => setFormat(e.target.value as AgentClient)}
          >
            <option value="auto">{clientLabel('auto')}</option>
            {CLIENT_IDS.map((c) => (
              <option key={c} value={c}>
                {clientLabel(c)}
              </option>
            ))}
          </select>
        </span>
        <button
          type="button"
          className="u-set-primary"
          disabled={locked}
          aria-busy={picking || undefined}
          onClick={pick}
        >
          {picking ? t('settings.roots.adding') : t('settings.roots.addButton')}
        </button>
      </div>
    </Card>
  )
}
