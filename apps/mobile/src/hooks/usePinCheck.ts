import { useCallback, useEffect, useState } from 'react';
import { useAuth } from '@/src/context/AuthContext';
import { useToast } from '@/src/context/ToastContext';
import { getPinWait, type PinResult } from '@/src/lib/appLock';
import { formatWait } from '@/src/lib/pinPolicy';

/**
 * Runs a PIN check and turns the outcome into UI state: an error message, a live
 * countdown while attempts are blocked, and sign-out once none are left. Shared by
 * the lock screen and the settings screens that ask for the current PIN.
 */
export function usePinCheck(verify: (pin: string) => Promise<PinResult>) {
  const { logout } = useAuth();
  const { showToast } = useToast();
  const [message, setMessage] = useState<string | undefined>();
  const [blockedUntil, setBlockedUntil] = useState(0);
  const [now, setNow] = useState(() => Date.now());

  const block = useCallback((ms: number) => {
    const t = Date.now();
    setNow(t);
    setBlockedUntil(ms > 0 ? t + ms : 0);
  }, []);

  // A wait started before the app was closed still applies.
  useEffect(() => {
    getPinWait().then(block).catch(() => {});
  }, [block]);

  const waiting = blockedUntil > now;
  useEffect(() => {
    if (!waiting) return;
    const timer = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(timer);
  }, [waiting]);

  /** Resolves true when the PIN was correct. */
  const check = useCallback(
    async (pin: string): Promise<boolean> => {
      setMessage(undefined);
      let result: PinResult;
      try {
        result = await verify(pin);
      } catch {
        setMessage("Couldn't read your PIN. Log in with your password.");
        return false;
      }
      switch (result.status) {
        case 'ok':
          return true;
        case 'blocked':
          block(result.waitMs);
          return false;
        case 'exhausted':
          showToast('Too many wrong PINs. Log in with your password.', 'error');
          await logout({ clearLock: true });
          return false;
        case 'wrong':
          block(result.waitMs);
          setMessage(
            result.attemptsLeft <= 5
              ? `Incorrect PIN. ${result.attemptsLeft} ${result.attemptsLeft === 1 ? 'try' : 'tries'} left.`
              : 'Incorrect PIN. Try again.'
          );
          return false;
      }
    },
    [verify, block, logout, showToast]
  );

  return {
    check,
    waiting,
    message: waiting ? `Too many tries. Wait ${formatWait(blockedUntil - now)}.` : message,
    setMessage,
  };
}
