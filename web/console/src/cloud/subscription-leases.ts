import { parseEnvelopeChannel } from "./crypto.ts"

export const RELAY_SUBSCRIPTION_LIMIT = 8
export const SUBSCRIPTION_IDLE_MS = 2 * 60 * 1000
export const RESUBSCRIBE_LIMIT = 2

const TERMINAL_DATA_CHANNEL_RE = /^termd?\/[A-Za-z0-9_-]{1,128}\/[A-Za-z0-9_-]{1,128}\/[A-Za-z0-9_-]{22}$/
const TERMINAL_REPLY_CHANNEL_RE = /^termr\/[A-Za-z0-9_-]{1,128}\/[A-Za-z0-9_-]{1,128}\/[A-Za-z0-9_-]{22}$/

export type SubscriptionFrameType = "subscribe" | "unsubscribe"

export interface SubscriptionFrame {
  type: SubscriptionFrameType
  channels: string[]
}

export interface SubscriptionLeaseOptions {
  limit?: number | (() => number)
  idleMs?: number | (() => number)
  resubscribeLimit?: number
  now: () => number
  sendFrame?: (type: SubscriptionFrameType, channels: string[]) => void
  dispatchFrame?: (type: SubscriptionFrameType, channels: string[]) => void
  onTrim?: (incoming: number, keep: readonly string[]) => void
  onResubscribe?: (channels: string[]) => void
}

export function validateSubscriptionChannel(channel: string): void {
  if (TERMINAL_DATA_CHANNEL_RE.test(channel) || TERMINAL_REPLY_CHANNEL_RE.test(channel)) return
  parseEnvelopeChannel(channel)
}

/**
 * Owns per-socket relay subscription leases, hold counts, in-flight subscribe/unsubscribe
 * frames, lazy idle/LRU eviction under the relay's per-socket channel ceiling, and
 * bounded reconciliation when the relay reports a missing channel or refuses a frame.
 */
export class SubscriptionLeaseManager {
  readonly resubscribeLimit: number
  pendingSubscriptions = new Set<string>()
  socketSubscriptions = new Map<string, number>()
  subscriptionHolds = new Map<string, number>()
  subscriptionFrames: SubscriptionFrame[] = []
  resubscribes = new Map<string, number>()

  private readonly readLimit: () => number
  private readonly readIdleMs: () => number
  private readonly now: () => number
  private readonly sendFrame: ((type: SubscriptionFrameType, channels: string[]) => void) | null
  private readonly dispatchFrame: (type: SubscriptionFrameType, channels: string[]) => void
  private readonly onTrim: (incoming: number, keep: readonly string[]) => void
  private readonly onResubscribe: (channels: string[]) => void

  constructor(options: SubscriptionLeaseOptions) {
    const limitOption = options.limit ?? RELAY_SUBSCRIPTION_LIMIT
    const idleOption = options.idleMs ?? SUBSCRIPTION_IDLE_MS
    this.readLimit = typeof limitOption === "function" ? limitOption : () => limitOption
    this.readIdleMs = typeof idleOption === "function" ? idleOption : () => idleOption
    this.resubscribeLimit = options.resubscribeLimit ?? RESUBSCRIBE_LIMIT
    this.now = options.now
    this.sendFrame = options.sendFrame ?? null
    this.dispatchFrame = options.dispatchFrame ?? ((type, channels) => this.send(type, channels))
    this.onTrim = options.onTrim ?? ((incoming, keep) => { this.trim(incoming, keep) })
    this.onResubscribe = options.onResubscribe ?? ((channels) => { this.subscribe(channels, true) })
  }

  get limit(): number {
    return this.readLimit()
  }

  get idleMs(): number {
    return this.readIdleMs()
  }

  subscribe(channels: readonly string[], ready: boolean): void {
    if (!Array.isArray(channels) || channels.length === 0) {
      throw new TypeError("subscribe needs channels")
    }
    for (const channel of channels) validateSubscriptionChannel(channel)
    const at = this.now()
    const fresh: string[] = []
    for (const channel of channels) {
      this.pendingSubscriptions.delete(channel)
      this.pendingSubscriptions.add(channel)
      if (this.socketSubscriptions.has(channel)) {
        this.socketSubscriptions.delete(channel)
        this.socketSubscriptions.set(channel, at)
      } else if (!fresh.includes(channel)) {
        fresh.push(channel)
      }
    }
    if (!ready) {
      let over = this.pendingSubscriptions.size - this.limit
      for (const channel of Array.from(this.pendingSubscriptions)) {
        if (over <= 0) break
        if (this.subscriptionHolds.get(channel)) continue
        this.pendingSubscriptions.delete(channel)
        over -= 1
      }
      return
    }
    this.onTrim(fresh.length, channels)
    const room = Math.max(0, this.limit - this.socketSubscriptions.size)
    if (fresh.length > room) {
      const dropped = fresh.splice(0, fresh.length - room)
      for (const channel of dropped) this.pendingSubscriptions.delete(channel)
    }
    if (fresh.length === 0) return
    this.dispatchFrame("subscribe", fresh)
    for (const channel of fresh) this.socketSubscriptions.set(channel, at)
  }

  send(type: SubscriptionFrameType, channels: readonly string[]): void {
    if (this.sendFrame) this.sendFrame(type, channels.slice())
    this.subscriptionFrames.push({ type, channels: channels.slice() })
  }

  replayOnReady(): string[] {
    if (this.pendingSubscriptions.size === 0) return []
    const channels = Array.from(this.pendingSubscriptions).slice(-this.limit)
    this.pendingSubscriptions.clear()
    for (const channel of channels) this.pendingSubscriptions.add(channel)
    const at = this.now()
    this.socketSubscriptions.clear()
    for (const channel of channels) this.socketSubscriptions.set(channel, at)
    this.dispatchFrame("subscribe", channels)
    return channels
  }

  forgetSocket(): void {
    this.socketSubscriptions.clear()
    this.subscriptionFrames.length = 0
    this.resubscribes.clear()
  }

  hold(channel: string): void {
    this.subscriptionHolds.set(channel, (this.subscriptionHolds.get(channel) ?? 0) + 1)
  }

  release(channel: string): void {
    const holds = (this.subscriptionHolds.get(channel) ?? 0) - 1
    if (holds > 0) this.subscriptionHolds.set(channel, holds)
    else this.subscriptionHolds.delete(channel)
    if (this.socketSubscriptions.has(channel)) {
      this.socketSubscriptions.delete(channel)
      this.socketSubscriptions.set(channel, this.now())
    }
  }

  hasRoom(channel: string): boolean {
    return Boolean(this.subscriptionHolds.get(channel)) || this.subscriptionHolds.size < this.limit
  }

  trim(incoming: number, keep: readonly string[] = []): string[] {
    const at = this.now()
    const drop: string[] = []
    const free: string[] = []
    for (const [channel, usedAt] of this.socketSubscriptions.entries()) {
      if (keep.includes(channel) || this.subscriptionHolds.get(channel)) continue
      if (at - usedAt >= this.idleMs) drop.push(channel)
      else free.push(channel)
    }
    let over = this.socketSubscriptions.size - drop.length + incoming - this.limit
    for (let i = 0; i < free.length && over > 0; i += 1, over -= 1) drop.push(free[i])
    if (drop.length === 0) return []
    for (const channel of drop) {
      this.socketSubscriptions.delete(channel)
      this.pendingSubscriptions.delete(channel)
    }
    const chunkSize = this.limit > 0 ? this.limit : drop.length
    for (let start = 0; start < drop.length; start += chunkSize) {
      this.dispatchFrame("unsubscribe", drop.slice(start, start + chunkSize))
    }
    return drop
  }

  subscribesInFlight(): Set<string> {
    const coming = new Set<string>()
    for (const sent of this.subscriptionFrames) {
      if (sent.type !== "subscribe") continue
      for (const channel of sent.channels) coming.add(channel)
    }
    return coming
  }

  reconcile(frameChannels: unknown, ready: boolean): string[] {
    this.subscriptionFrames.shift()
    if (!Array.isArray(frameChannels)) return []
    const held = new Set<string>(frameChannels.filter((c): c is string => typeof c === "string"))
    const coming = this.subscribesInFlight()
    const wanted = new Set<string>(this.socketSubscriptions.keys())
    for (const channel of this.subscriptionHolds.keys()) wanted.add(channel)
    const again: string[] = []
    for (const channel of wanted) {
      if (held.has(channel) || coming.has(channel)) continue
      this.socketSubscriptions.delete(channel)
      const tries = this.resubscribes.get(channel) ?? 0
      if (tries >= this.resubscribeLimit) continue
      this.resubscribes.set(channel, tries + 1)
      again.push(channel)
    }
    if (again.length > 0 && ready) this.onResubscribe(again)
    return again
  }

  recordRefusal(): string[] {
    const refused = this.subscriptionFrames.shift()
    if (!refused || refused.type !== "subscribe") return []
    const coming = this.subscribesInFlight()
    const retracted = refused.channels.filter((channel) => !coming.has(channel))
    for (const channel of retracted) this.socketSubscriptions.delete(channel)
    return retracted
  }

  channelsForMachine(machine: string, decodeSegment: (segment: string) => string): string[] {
    return Array.from(this.pendingSubscriptions).filter((name) => {
      const parts = name.split("/")
      return Boolean(parts[1]) && decodeSegment(parts[1]) === machine
    })
  }
}
