import { t } from '../i18n'
import type { AgentClient } from './types'
import type { Tone } from './ui'

export const CLIENT_IDS: readonly Exclude<AgentClient, 'auto'>[] = [
  'claude',
  'antigravity',
  'codex',
]

export function isKnownClient(value: string | null | undefined): value is Exclude<AgentClient, 'auto'> {
  return value === 'claude' || value === 'antigravity' || value === 'codex'
}

export function clientLabel(client: AgentClient | string | undefined): string {
  switch (client) {
    case 'claude':
      return t('usage.clientClaude')
    case 'antigravity':
      return t('usage.clientAntigravity')
    case 'codex':
      return t('usage.clientCodex')
    case 'auto':
      return t('usage.clientAuto')
    default:
      return client || t('usage.clientClaude')
  }
}

export function clientTone(client: AgentClient | string | undefined): Tone {
  switch (client) {
    case 'antigravity':
      return 'good'
    case 'codex':
      return 'plain'
    default:
      return 'muted'
  }
}
