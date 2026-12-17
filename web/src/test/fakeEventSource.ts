import { act } from '@testing-library/react'
import { vi } from 'vitest'

// A stand-in for the browser's EventSource (jsdom has none). Tests drive
// it by hand: open(), emit('snapshot', {...}), fail(), and read
// `FakeEventSource.instances` to see what the code under test opened.
export class FakeEventSource extends EventTarget {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSED = 2
  static instances: FakeEventSource[] = []

  readonly url: string
  readyState = 0
  onopen: ((e: Event) => void) | null = null
  onerror: ((e: Event) => void) | null = null
  closed = false

  constructor(url: string | URL) {
    super()
    this.url = String(url)
    FakeEventSource.instances.push(this)
  }

  close() {
    this.closed = true
    this.readyState = FakeEventSource.CLOSED
  }

  open() {
    act(() => {
      this.readyState = FakeEventSource.OPEN
      this.onopen?.(new Event('open'))
    })
  }

  /** Sends one event; `data` is JSON-encoded unless it is already a string. */
  emit(type: string, data: unknown) {
    act(() => {
      this.dispatchEvent(new MessageEvent(type, { data: typeof data === 'string' ? data : JSON.stringify(data) }))
    })
  }

  /** A dropped connection: the browser retries (CONNECTING) unless `fatal`. */
  fail(fatal = false) {
    act(() => {
      this.readyState = fatal ? FakeEventSource.CLOSED : FakeEventSource.CONNECTING
      this.onerror?.(new Event('error'))
    })
  }

  static latest(): FakeEventSource {
    const es = FakeEventSource.instances.at(-1)
    if (!es) throw new Error('no EventSource was opened')
    return es
  }
}

/** Installs the fake as the global EventSource for one test. */
export function installFakeEventSource() {
  FakeEventSource.instances = []
  vi.stubGlobal('EventSource', FakeEventSource)
  return FakeEventSource
}
