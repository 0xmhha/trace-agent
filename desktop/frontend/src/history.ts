import { useSyncExternalStore } from 'react'

/** Browser history tracking and mouse/keyboard Back & Forward navigation. */
export type NavSnapshot = {
  readonly canBack: boolean
  readonly canForward: boolean
}

type NavDirection = 'back' | 'forward'

const NAV_INDEX_KEY = '__traceNavIdx'
const NATIVE_NAV_EVENT = 'trace-agent:nav'
// Wait briefly for Chromium's native popstate on hardware Back/Forward buttons
// before issuing a fallback history.back()/forward(), preventing double steps.
const NATIVE_POP_GRACE_MS = 35
// Ignore duplicate mouseup/auxclick/native signals belonging to one click.
const GESTURE_DEDUPE_MS = 80

type NavStateRecord = Record<string, unknown>

let trackerInstalled = false
let currentIdx = 0
let maxIdx = 0
let snapshot: NavSnapshot = { canBack: false, canForward: false }
let lastPopAt = 0
let lastTriggerAt = 0
let nativePush: History['pushState'] | null = null
let nativeReplace: History['replaceState'] | null = null

const listeners = new Set<() => void>()

function isRecord(value: unknown): value is NavStateRecord {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function readNavIndex(state: unknown): number | null {
  if (!isRecord(state)) return null
  const idx = state[NAV_INDEX_KEY]
  return typeof idx === 'number' && Number.isFinite(idx) ? idx : null
}

function stampState(data: unknown, idx: number): NavStateRecord {
  return isRecord(data) ? { ...data, [NAV_INDEX_KEY]: idx } : { [NAV_INDEX_KEY]: idx }
}

function updateSnapshot(): void {
  const canBack = currentIdx > 0
  const canForward = currentIdx < maxIdx
  if (snapshot.canBack === canBack && snapshot.canForward === canForward) return
  snapshot = { canBack, canForward }
  for (const listener of listeners) listener()
}

function syncFromLocation(markPop: boolean): void {
  if (markPop) lastPopAt = Date.now()
  const idx = readNavIndex(window.history.state)
  if (idx !== null) {
    currentIdx = idx
    if (idx > maxIdx) maxIdx = idx
  } else if (nativeReplace) {
    // Unindexed entry created outside pushState (e.g. direct location.hash assignment).
    currentIdx += 1
    maxIdx = currentIdx
    nativeReplace(stampState(window.history.state, currentIdx), '', window.location.href)
  }
  updateSnapshot()
}

/**
 * Installs idempotent tracking over window.history so Back/Forward UI states
 * stay accurate across Trace routes, Usage routes, and direct hash writes.
 */
export function installHistoryTracker(): void {
  if (trackerInstalled) return
  trackerInstalled = true

  nativePush = window.history.pushState.bind(window.history)
  nativeReplace = window.history.replaceState.bind(window.history)

  const initialIdx = readNavIndex(window.history.state)
  if (initialIdx !== null) {
    currentIdx = initialIdx
    maxIdx = initialIdx
  } else {
    currentIdx = 0
    maxIdx = 0
    nativeReplace(stampState(window.history.state, 0), '', window.location.href)
  }

  window.history.pushState = (data: unknown, unused: string, url?: string | URL | null) => {
    currentIdx += 1
    maxIdx = currentIdx
    nativePush!(stampState(data, currentIdx), unused, url)
    updateSnapshot()
  }

  window.history.replaceState = (data: unknown, unused: string, url?: string | URL | null) => {
    const explicit = readNavIndex(data)
    if (explicit !== null) {
      currentIdx = explicit
      if (explicit > maxIdx) maxIdx = explicit
    }
    nativeReplace!(stampState(data, currentIdx), unused, url)
    updateSnapshot()
  }

  window.addEventListener('popstate', () => syncFromLocation(true))
  window.addEventListener('hashchange', () => syncFromLocation(false))
  updateSnapshot()
}

function subscribe(listener: () => void): () => void {
  installHistoryTracker()
  listeners.add(listener)
  return () => listeners.delete(listener)
}

function getSnapshot(): NavSnapshot {
  installHistoryTracker()
  return snapshot
}

/** React hook returning whether in-app Back and Forward navigation are available. */
export function useNavState(): NavSnapshot {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

export function canGoBack(): boolean {
  installHistoryTracker()
  return currentIdx > 0
}

export function canGoForward(): boolean {
  installHistoryTracker()
  return currentIdx < maxIdx
}

export function goBack(): boolean {
  if (!canGoBack()) return false
  window.history.back()
  return true
}

export function goForward(): boolean {
  if (!canGoForward()) return false
  window.history.forward()
  return true
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  if (target.isContentEditable) return true
  return target.closest('input, textarea, select') !== null
}

function triggerDirection(dir: NavDirection): void {
  const now = Date.now()
  if (now - lastTriggerAt < GESTURE_DEDUPE_MS) return
  lastTriggerAt = now
  window.setTimeout(() => {
    if (lastPopAt >= now) return
    if (dir === 'back') goBack()
    else goForward()
  }, NATIVE_POP_GRACE_MS)
}

function mouseDirection(button: number): NavDirection | null {
  if (button === 3) return 'back'
  if (button === 4) return 'forward'
  return null
}

/**
 * Registers mouse side-button (button 3/4), keyboard shortcut (Alt+Arrow, Cmd+[ / ]),
 * and macOS native NSEvent navigation bridges. Returns a cleanup callback.
 */
export function installInputNavigation(): () => void {
  installHistoryTracker()

  const onMouse = (e: MouseEvent) => {
    const dir = mouseDirection(e.button)
    if (!dir) return
    e.preventDefault()
    triggerDirection(dir)
  }

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.defaultPrevented || isEditableTarget(e.target)) return
    if (e.altKey && !e.metaKey && !e.ctrlKey && !e.shiftKey) {
      if (e.key === 'ArrowLeft') {
        e.preventDefault()
        triggerDirection('back')
      } else if (e.key === 'ArrowRight') {
        e.preventDefault()
        triggerDirection('forward')
      }
      return
    }
    if (e.metaKey && !e.altKey && !e.ctrlKey && !e.shiftKey) {
      if (e.key === '[') {
        e.preventDefault()
        triggerDirection('back')
      } else if (e.key === ']') {
        e.preventDefault()
        triggerDirection('forward')
      }
    }
  }

  const onNativeNav = (e: Event) => {
    const detail = (e as CustomEvent<unknown>).detail
    if (detail === 'back' || detail === 'forward') triggerDirection(detail)
  }

  window.addEventListener('mouseup', onMouse, true)
  window.addEventListener('auxclick', onMouse, true)
  window.addEventListener('keydown', onKeyDown)
  window.addEventListener(NATIVE_NAV_EVENT, onNativeNav)

  return () => {
    window.removeEventListener('mouseup', onMouse, true)
    window.removeEventListener('auxclick', onMouse, true)
    window.removeEventListener('keydown', onKeyDown)
    window.removeEventListener(NATIVE_NAV_EVENT, onNativeNav)
  }
}
