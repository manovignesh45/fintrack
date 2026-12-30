import * as SecureStore from 'expo-secure-store';
import * as Crypto from 'expo-crypto';
import * as LocalAuthentication from 'expo-local-authentication';
import { MAX_PIN_ATTEMPTS, delayAfter, remainingWait, type PinAttempts } from './pinPolicy';

/**
 * App-lock storage helper. Owns the device-local PIN + biometric preference used
 * to gate an already-authenticated session (see AppLockContext). The PIN is a
 * quick-unlock credential — it never leaves the device and is never sent to the
 * backend. Keys follow the existing `fintrack_*` SecureStore convention used by
 * TokenCache in src/api/client.ts.
 */
const PIN_HASH_KEY = 'fintrack_pin_hash';
const PIN_SALT_KEY = 'fintrack_pin_salt';
const PIN_OWNER_KEY = 'fintrack_pin_owner';
const PIN_ATTEMPTS_KEY = 'fintrack_pin_attempts';
const BIOMETRIC_KEY = 'fintrack_biometric_enabled';

function toHex(bytes: Uint8Array): string {
  return Array.from(bytes)
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

async function hashPin(pin: string, salt: string): Promise<string> {
  return Crypto.digestStringAsync(Crypto.CryptoDigestAlgorithm.SHA256, `${salt}:${pin}`);
}

// The lock context mirrors this storage. Notifying it on every change is what
// keeps the two in step: a PIN wiped by logout must also stop the app locking.
const listeners = new Set<() => void>();

export function onLockConfigChange(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function notify() {
  listeners.forEach((l) => l());
}

/** Store a salted SHA-256 hash of the PIN for this user. Overwrites any existing PIN. */
export async function setPin(pin: string, userId: number): Promise<void> {
  const salt = toHex(Crypto.getRandomBytes(16));
  const hash = await hashPin(pin, salt);
  await SecureStore.setItemAsync(PIN_OWNER_KEY, String(userId));
  await SecureStore.setItemAsync(PIN_SALT_KEY, salt);
  await SecureStore.setItemAsync(PIN_HASH_KEY, hash);
  await resetPinAttempts();
  notify();
}

async function readAttempts(): Promise<PinAttempts> {
  const raw = await SecureStore.getItemAsync(PIN_ATTEMPTS_KEY);
  if (!raw) return { count: 0, until: 0 };
  const [count, until] = raw.split(':').map(Number);
  return { count: count || 0, until: until || 0 };
}

export async function resetPinAttempts(): Promise<void> {
  await SecureStore.deleteItemAsync(PIN_ATTEMPTS_KEY);
}

/** Milliseconds until another PIN may be tried (0 = now). */
export async function getPinWait(): Promise<number> {
  return remainingWait(await readAttempts(), Date.now());
}

export type PinResult =
  | { status: 'ok' }
  | { status: 'wrong'; attemptsLeft: number; waitMs: number }
  /** Not checked: still waiting after earlier wrong attempts. */
  | { status: 'blocked'; waitMs: number }
  /** No attempts left. The caller must sign out and require the password. */
  | { status: 'exhausted' };

/** Check a PIN, enforcing the attempt limit. Throws if secure storage fails. */
export async function verifyPin(pin: string): Promise<PinResult> {
  const attempts = await readAttempts();
  if (attempts.count >= MAX_PIN_ATTEMPTS) return { status: 'exhausted' };
  const wait = remainingWait(attempts, Date.now());
  if (wait > 0) return { status: 'blocked', waitMs: wait };

  const salt = await SecureStore.getItemAsync(PIN_SALT_KEY);
  const stored = await SecureStore.getItemAsync(PIN_HASH_KEY);
  if (!salt || !stored) throw new Error('PIN is missing from secure storage');

  // Count the attempt before checking it, so killing the app can't undo it.
  const count = attempts.count + 1;
  const waitMs = delayAfter(count);
  await SecureStore.setItemAsync(PIN_ATTEMPTS_KEY, `${count}:${Date.now() + waitMs}`);

  if ((await hashPin(pin, salt)) === stored) {
    await resetPinAttempts();
    return { status: 'ok' };
  }
  if (count >= MAX_PIN_ATTEMPTS) return { status: 'exhausted' };
  return { status: 'wrong', attemptsLeft: MAX_PIN_ATTEMPTS - count, waitMs };
}

export async function isPinSet(): Promise<boolean> {
  const stored = await SecureStore.getItemAsync(PIN_HASH_KEY);
  return !!stored;
}

/** Remove the PIN and, implicitly, biometric unlock (which requires a PIN). */
export async function clearPin(): Promise<void> {
  try {
    await SecureStore.deleteItemAsync(PIN_HASH_KEY);
    await SecureStore.deleteItemAsync(PIN_SALT_KEY);
    await SecureStore.deleteItemAsync(PIN_OWNER_KEY);
    await SecureStore.deleteItemAsync(BIOMETRIC_KEY);
    await resetPinAttempts();
  } finally {
    notify();
  }
}

/**
 * After a password login: keep the PIN only if it belongs to this user, so one
 * person's PIN or fingerprint never guards someone else's account.
 */
export async function reconcilePinOwner(userId: number): Promise<void> {
  if (!(await isPinSet())) return;
  if ((await SecureStore.getItemAsync(PIN_OWNER_KEY)) === String(userId)) {
    // The password proves who this is, so earlier wrong PINs no longer count.
    await resetPinAttempts();
  } else {
    await clearPin();
  }
}

/** PINs saved by older versions have no owner: assign the restored session's user. */
export async function adoptLegacyPin(userId: number): Promise<void> {
  if ((await isPinSet()) && !(await SecureStore.getItemAsync(PIN_OWNER_KEY))) {
    await SecureStore.setItemAsync(PIN_OWNER_KEY, String(userId));
  }
}

export async function isBiometricEnabled(): Promise<boolean> {
  const v = await SecureStore.getItemAsync(BIOMETRIC_KEY);
  return v === '1';
}

export async function setBiometricEnabled(enabled: boolean): Promise<void> {
  if (enabled) {
    await SecureStore.setItemAsync(BIOMETRIC_KEY, '1');
  } else {
    await SecureStore.deleteItemAsync(BIOMETRIC_KEY);
  }
  notify();
}

export interface BiometricCapability {
  /** A strong biometric is enrolled and can be used to unlock. */
  available: boolean;
  /** Human label for the primary supported modality, e.g. "Fingerprint". */
  label: string;
}

export async function getBiometricCapability(): Promise<BiometricCapability> {
  const [level, types] = await Promise.all([
    LocalAuthentication.getEnrolledLevelAsync(),
    LocalAuthentication.supportedAuthenticationTypesAsync(),
  ]);

  // Prefer Fingerprint: many Android devices report FACIAL_RECOGNITION as a
  // supported type even when only a fingerprint is enrolled, so checking facial
  // first mislabels them. iPhones with Face ID never report FINGERPRINT, so they
  // still fall through to the correct label.
  let label = 'Biometrics';
  if (types.includes(LocalAuthentication.AuthenticationType.FINGERPRINT)) {
    label = 'Fingerprint';
  } else if (types.includes(LocalAuthentication.AuthenticationType.FACIAL_RECOGNITION)) {
    label = 'Face ID';
  } else if (types.includes(LocalAuthentication.AuthenticationType.IRIS)) {
    label = 'Iris';
  }

  // Camera-only face unlock is "weak" and can be fooled by a photo.
  return { available: level === LocalAuthentication.SecurityLevel.BIOMETRIC_STRONG, label };
}

/** Prompt the OS biometric sheet. `lockedOut` = too many failed scans. */
export async function authenticateBiometric(
  promptMessage = 'Unlock FinTrack',
  cancelLabel = 'Use PIN'
): Promise<{ success: boolean; lockedOut: boolean }> {
  const result = await LocalAuthentication.authenticateAsync({
    promptMessage,
    cancelLabel,
    // Our own PIN is the fallback. The phone's pattern/passcode, which other
    // people often know, must not open the app.
    disableDeviceFallback: true,
    biometricsSecurityLevel: 'strong',
  });
  return { success: result.success, lockedOut: !result.success && result.error === 'lockout' };
}
