// `npm run dev:mock` only. The browser's EventSource talks to the network
// directly, not through `fetch`, so the mock API (which replaces fetch)
// can't answer it. MockEventSource is a small stand-in: it fetches the
// URL through the (mocked) fetch and parses the text/event-stream body
// itself, so the mock stream is real SSE text, frame for frame.

export interface SseFrame {
  event: string
  data: string
  id?: string
}

/**
 * Splits SSE text into frames (a blank line ends one). Returns the
 * complete frames and the unfinished rest, to prepend to the next chunk.
 * `retry:` lines and `: comment` lines carry no event and are skipped.
 */
export function parseSse(text: string): { frames: SseFrame[]; rest: string } {
  const blocks = text.replace(/\r\n?/g, '\n').split('\n\n')
  const rest = blocks.pop() ?? ''
  const frames: SseFrame[] = []
  for (const block of blocks) {
    let event = 'message'
    let id: string | undefined
    const data: string[] = []
    for (const line of block.split('\n')) {
      if (line === '' || line.startsWith(':')) continue
      const colon = line.indexOf(':')
      const field = colon === -1 ? line : line.slice(0, colon)
      const value = colon === -1 ? '' : line.slice(colon + 1).replace(/^ /, '')
      if (field === 'event') event = value
      else if (field === 'data') data.push(value)
      else if (field === 'id') id = value
    }
    if (data.length) frames.push({ event, data: data.join('\n'), id })
  }
  return { frames, rest }
}

export class MockEventSource extends EventTarget {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSED = 2
  readonly CONNECTING = 0
  readonly OPEN = 1
  readonly CLOSED = 2

  readonly url: string
  readonly withCredentials = false
  readyState = 0
  onopen: ((e: Event) => void) | null = null
  onerror: ((e: Event) => void) | null = null
  onmessage: ((e: MessageEvent) => void) | null = null
  private readonly abort = new AbortController()

  constructor(url: string | URL) {
    super()
    this.url = String(url)
    void this.run()
  }

  close() {
    this.readyState = this.CLOSED
    this.abort.abort()
  }

  private async run() {
    try {
      const response = await fetch(new URL(this.url, window.location.href), { signal: this.abort.signal })
      if (!response.ok || !response.body) throw new Error(`stream answered ${response.status}`)
      this.readyState = this.OPEN
      this.onopen?.(new Event('open'))
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
      let buffer = ''
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        const { frames, rest } = parseSse(buffer + value)
        buffer = rest
        for (const f of frames) {
          const e = new MessageEvent(f.event, { data: f.data, lastEventId: f.id ?? '' })
          if (f.event === 'message') this.onmessage?.(e)
          this.dispatchEvent(e)
        }
      }
    } catch {
      // Aborted by close(), or the mock failed: nothing more to deliver.
    }
    if (this.readyState !== this.CLOSED) {
      this.readyState = this.CLOSED
      this.onerror?.(new Event('error'))
    }
  }
}
