import { describe, expect, it, vi } from 'vitest'
import { Realtime } from './realtime'

class FakeSocket {
  static readonly OPEN = 1
  readyState = FakeSocket.OPEN
  sent: string[] = []
  onopen: (() => void) | null = null
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  onclose: (() => void) | null = null
  closed = false

  send(data: string) {
    this.sent.push(data)
  }

  close() {
    this.closed = true
    this.onclose?.()
  }
}

describe('Realtime', () => {
  it('opens only one socket when multiple resources are followed synchronously', async () => {
    const sockets: FakeSocket[] = []
    let resolveTicket!: (value: string) => void
    const ticket = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolveTicket = resolve
        }),
    )

    const states: string[] = []
    const rt = new Realtime({
      ticket,
      url: 'ws://localhost/api/v1/realtime',
      socket: () => {
        const s = new FakeSocket()
        sockets.push(s)
        return s as unknown as WebSocket
      },
      onStateChange: (s) => states.push(s),
    })

    rt.follow('base', 'b1', () => {})
    rt.follow('table', 't1', () => {})

    expect(ticket).toHaveBeenCalledTimes(1)
    resolveTicket('rt_test_ticket')
    await Promise.resolve()
    await Promise.resolve()

    expect(sockets).toHaveLength(1)
    const ws = sockets[0]
    expect(ws).toBeDefined()
    ws?.onopen?.()
    expect(ws?.sent).toEqual([JSON.stringify({ type: 'ticket', ticket: 'rt_test_ticket' })])

    ws?.onmessage?.({
      data: JSON.stringify({ type: 'ready', protocol: 1 }),
    } as MessageEvent<string>)
    expect(rt.getState()).toBe('open')
    expect(ws?.sent.slice(1)).toEqual([
      JSON.stringify({ type: 'subscribe', resource: 'base', id: 'b1' }),
      JSON.stringify({ type: 'subscribe', resource: 'table', id: 't1' }),
    ])

    rt.stop()
    expect(rt.getState()).toBe('ended')
  })
})
