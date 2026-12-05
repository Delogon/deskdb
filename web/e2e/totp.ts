import { createHmac } from 'node:crypto'

const BASE32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

function base32Decode(input: string): Buffer {
  const bytes: number[] = []
  let bits = 0
  let value = 0
  for (const char of input.replace(/[\s=]/g, '').toUpperCase()) {
    const index = BASE32.indexOf(char)
    if (index < 0) throw new Error(`Not a base32 key: ${input}`)
    value = (value << 5) | index
    bits += 5
    if (bits >= 8) {
      bytes.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return Buffer.from(bytes)
}

/**
 * The six-digit code (RFC 6238, SHA-1, 30 seconds) an authenticator app shows
 * for a base32 key. `stepOffset` picks a neighbouring 30-second step: the
 * server accepts one step either side of now, and refuses a step it already
 * accepted, so a test that uses two codes takes two different steps.
 */
export function totpCode(secret: string, stepOffset = 0, now = Date.now()): string {
  const step = Math.floor(now / 1000 / 30) + stepOffset
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(step))
  const mac = createHmac('sha1', base32Decode(secret)).update(counter).digest()
  const offset = (mac[mac.length - 1] ?? 0) & 0x0f
  const binary =
    (((mac[offset] ?? 0) & 0x7f) << 24) |
    (((mac[offset + 1] ?? 0) & 0xff) << 16) |
    (((mac[offset + 2] ?? 0) & 0xff) << 8) |
    ((mac[offset + 3] ?? 0) & 0xff)
  return String(binary % 1_000_000).padStart(6, '0')
}

/**
 * Waits until the current 30-second step has at least `marginMs` left. A code
 * one step away from now stops being accepted when the step changes between
 * computing it and the server checking it, so call this right before
 * `totpCode(key, ±1)`.
 */
export async function awayFromStepEdge(marginMs = 8_000): Promise<void> {
  const left = 30_000 - (Date.now() % 30_000)
  if (left < marginMs) await new Promise((resolve) => setTimeout(resolve, left + 250))
}
