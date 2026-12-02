import { goBack, goForward, useNavState } from './history'
import { t } from './i18n'

/** Shared Back and Forward navigation buttons placed in workspace headers. */
export function NavButtons() {
  const { canBack, canForward } = useNavState()
  return (
    <span className="navArrows">
      <button
        type="button"
        aria-label={t('shell.back')}
        title={t('shell.back')}
        disabled={!canBack}
        onClick={() => goBack()}
      >
        ←
      </button>
      <button
        type="button"
        aria-label={t('shell.forward')}
        title={t('shell.forward')}
        disabled={!canForward}
        onClick={() => goForward()}
      >
        →
      </button>
    </span>
  )
}
