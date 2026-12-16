import { useSyncExternalStore } from 'react'

// "Globe on/off", remembered in localStorage. A tiny store with
// useSyncExternalStore, so the header toggle and every page that shows a
// globe re-render together when it changes.
const KEY = 'contrail.globe'
const listeners = new Set<() => void>()

function read(): boolean {
  try {
    return localStorage.getItem(KEY) !== 'off'
  } catch {
    return true // storage blocked: default to on
  }
}

export function setGlobeEnabled(on: boolean) {
  try {
    localStorage.setItem(KEY, on ? 'on' : 'off')
  } catch {
    // ignore: the choice just won't survive a reload
  }
  listeners.forEach((notify) => notify())
}

function subscribe(notify: () => void) {
  listeners.add(notify)
  return () => listeners.delete(notify)
}

/** Whether the user wants the globe shown (default: yes). */
export function useGlobeEnabled(): boolean {
  return useSyncExternalStore(subscribe, read, () => true)
}
