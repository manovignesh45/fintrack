/** Pure PIN rules, kept free of native imports so they can be tested in Node. */

/** Wrong PINs allowed before the PIN is dropped and a password login is needed. */
export const MAX_PIN_ATTEMPTS = 10;

const SECOND = 1000;
const MINUTE = 60 * SECOND;
/** Wait imposed after the 5th, 6th, 7th, 8th and 9th consecutive wrong PIN. */
const DELAYS = [30 * SECOND, MINUTE, 5 * MINUTE, 15 * MINUTE, 30 * MINUTE];

export interface PinAttempts {
  count: number;
  /** Epoch ms before which no further attempt is accepted. */
  until: number;
}

export function delayAfter(count: number): number {
  if (count < 5) return 0;
  return DELAYS[Math.min(count - 5, DELAYS.length - 1)];
}

/** Remaining wait. Capped, so moving the clock back can't lock someone out for years. */
export function remainingWait(a: PinAttempts, now: number): number {
  return Math.min(Math.max(a.until - now, 0), delayAfter(a.count));
}

/** Too easy to guess: 0000, 1234, 4321 and the like. */
export function isWeakPin(pin: string): boolean {
  const steps = [...pin].slice(1).map((d, i) => Number(d) - Number(pin[i]));
  return steps.every((s) => s === steps[0]) && Math.abs(steps[0]) <= 1;
}

export function formatWait(ms: number): string {
  const s = Math.ceil(ms / SECOND);
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`;
}
