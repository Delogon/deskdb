// The live connection to the server. It opens with a single-use ticket,
// follows resources on request, and finds its way back after a drop.
//
// What was sent while no connection existed is gone: the server keeps no
// copy for a client that is away. So after a reconnect the page is told to
// read its data again.

export type Resource = 'table' | 'base' | 'workspace' | 'user'

/** What changed about the records of a table. */
export type RecordsChanged = {
  tableId?: string
  /** "upsert" for records that were created or changed, "delete" for trashed ones. */
  kind?: 'upsert' | 'delete'
  /** The records, unless there were too many to list. */
  ids?: string[] | null
}

/** A comment of a record of the table was created, changed or deleted. */
export type CommentsChanged = {
  recordId?: string
  commentId?: string
  change?: string
}

/** The progress of a background field conversion, in a field.conversion event. */
export type FieldConversionEvent = {
  progress?: {
    fieldId: string
    state: 'running' | 'done' | 'cancelled' | 'failed'
    rowsDone: number
    rowsTotal?: number
    error?: string
  }
}

export type RealtimeMessage = {
  type: 'ready' | 'subscribed' | 'unsubscribed' | 'event' | 'presence' | 'error'
  protocol?: number
  resource?: string
  id?: string
  /** The name of the event, in an "event" message. */
  name?: string
  payload?: RecordsChanged & CommentsChanged & FieldConversionEvent
  /** Who is viewing the table, in a "presence" message. */
  users?: { id: string; name: string }[]
  code?: string
  message?: string
}

export type Listener = (message: RealtimeMessage) => void

export type RealtimeState =
  | 'idle'
  | 'connecting'
  | 'open'
  | 'retrying'
  /** The session has ended; there is nothing to reconnect to. */
  | 'ended'

export interface RealtimeOptions {
  /** Gets a fresh ticket. It rejects when the session has ended. */
  ticket: () => Promise<string>
  /** Where the realtime endpoint lives. */
  url?: string
  socket?: (url: string) => WebSocket
  /** Called after the connection was lost and opened again. */
  onResync?: () => void
  onStateChange?: (state: RealtimeState) => void
}

/** Waits before trying again: half a second, doubling, up to fifteen. */
function pause(attempt: number): number {
  return Math.min(500 * 2 ** attempt, 15_000)
}

type Following = {
  resource: Resource
  id: string
  listeners: Set<Listener>
}

export class Realtime {
  private readonly options: RealtimeOptions
  private readonly url: string
  private socket: WebSocket | null = null
  private readonly following = new Map<string, Following>()
  private state: RealtimeState = 'idle'
  private attempt = 0
  private hadConnection = false
  private stopped = false
  private timer: ReturnType<typeof setTimeout> | undefined
  private watchdog: ReturnType<typeof setTimeout> | undefined
  private opened = false

  constructor(options: RealtimeOptions) {
    this.options = options
    this.url = options.url ?? defaultUrl()
  }

  getState(): RealtimeState {
    return this.state
  }

  /** Hands every message to this function before the followers see it. */
  onMessage: (message: RealtimeMessage) => void = () => {}

  /**
   * Follows a resource: the listener hears what happens to it. The function
   * returned stops following it.
   */
  follow(resource: Resource, id: string, listener: Listener): () => void {
    const key = `${resource}:${id}`
    let entry = this.following.get(key)
    if (!entry) {
      entry = { resource, id, listeners: new Set() }
      this.following.set(key, entry)
      if (this.opened) {
        this.send({ type: 'subscribe', resource, id })
      }
    }
    entry.listeners.add(listener)
    this.connect()
    return () => {
      const current = this.following.get(key)
      if (!current) {
        return
      }
      current.listeners.delete(listener)
      if (current.listeners.size === 0) {
        this.following.delete(key)
        if (this.opened) {
          this.send({ type: 'unsubscribe', resource, id })
        }
      }
    }
  }

  /** Closes the connection for good. */
  stop() {
    this.stopped = true
    clearTimeout(this.timer)
    clearTimeout(this.watchdog)
    this.opened = false
    this.socket?.close()
    this.socket = null
    this.setState('ended')
  }

  private setState(state: RealtimeState) {
    this.state = state
    this.options.onStateChange?.(state)
  }

  private connect() {
    if (this.socket || this.stopped || this.state === 'connecting' || this.state === 'retrying') {
      return
    }
    this.setState('connecting')
    void this.open()
  }

  private async open() {
    let ticket: string
    try {
      ticket = await this.options.ticket()
    } catch {
      // The server cannot be reached right now, or the session has ended.
      // Only the session is final; the next follower tries again.
      this.socket = null
      this.setState('ended')
      return
    }
    if (this.stopped) {
      return
    }

    const socket = (this.options.socket ?? defaultSocket)(`${this.url}`)
    this.socket = socket
    socket.onopen = () => {
      // A connection must be opened with its ticket promptly, as on the server.
      this.watchdog = setTimeout(() => socket.close(), 10_000)
      socket.send(JSON.stringify({ type: 'ticket', ticket }))
    }
    socket.onmessage = (event: MessageEvent<string>) => this.receive(event.data)
    socket.onclose = () => this.closed(socket)
  }

  private receive(data: string) {
    let message: RealtimeMessage
    try {
      message = JSON.parse(data) as RealtimeMessage
    } catch {
      return
    }
    if (message.type === 'ready') {
      clearTimeout(this.watchdog)
      this.opened = true
      this.attempt = 0
      this.setState('open')
      for (const entry of this.following.values()) {
        this.send({ type: 'subscribe', resource: entry.resource, id: entry.id })
      }
      if (this.hadConnection) {
        this.options.onResync?.()
      }
      this.hadConnection = true
      return
    }
    this.onMessage(message)
    const entry =
      message.resource && message.id
        ? this.following.get(key(message.resource, message.id))
        : undefined
    if (entry) {
      for (const listener of entry.listeners) {
        listener(message)
      }
    }
  }

  private closed(socket: WebSocket) {
    if (this.socket !== socket) {
      return
    }
    this.socket = null
    this.opened = false
    clearTimeout(this.watchdog)
    if (this.stopped || this.following.size === 0) {
      this.setState(this.stopped ? 'ended' : 'idle')
      return
    }
    this.setState('retrying')
    this.timer = setTimeout(
      () => {
        this.setState('idle')
        this.connect()
      },
      pause(this.attempt++),
    )
  }

  private send(message: object) {
    if (this.socket?.readyState === WebSocket.OPEN) {
      this.socket.send(JSON.stringify(message))
    }
  }
}

function key(resource: string, id: string): string {
  return `${resource}:${id}`
}

function defaultUrl(): string {
  const secure = globalThis.location?.protocol === 'https:'
  return `${secure ? 'wss' : 'ws'}://${globalThis.location.host}/api/v1/realtime`
}

function defaultSocket(url: string): WebSocket {
  return new WebSocket(url)
}
