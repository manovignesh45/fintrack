import React, { createContext, useContext, useState, useEffect, useCallback, useRef } from 'react';
import { AppState, Keyboard, type AppStateStatus } from 'react-native';
import { useAuth } from './AuthContext';
import {
  authenticateBiometric,
  isBiometricEnabled,
  isPinSet,
  onLockConfigChange,
  resetPinAttempts,
  verifyPin,
  type PinResult,
} from '../lib/appLock';

/**
 * App-lock state. When a PIN is configured, a restored session starts *locked* on
 * cold start and re-locks after the app has been in the background longer than
 * LOCK_TIMEOUT_MS. The token itself stays in SecureStore (see TokenCache) — this
 * only gates the UI.
 */
interface AppLockContextType {
  /** A PIN is configured, so the lock feature is active. */
  lockEnabled: boolean;
  /** The signed-in session is locked; the lock screen must cover the app. */
  isLocked: boolean;
  /** Hide the app's content (locked, or in the background). */
  isCovered: boolean;
  /** Prompt for biometrics without being asked. False after a manual "Lock". */
  autoPrompt: boolean;
  /** Still resolving initial lock config on mount. */
  loading: boolean;
  unlockWithPin: (pin: string) => Promise<PinResult>;
  unlockWithBiometric: () => Promise<{ success: boolean; lockedOut: boolean }>;
  /** Whether biometric unlock is switched on (only meaningful with a PIN). */
  biometricEnabled: boolean;
  /** Lock immediately. */
  lockNow: () => void;
}

const LOCK_TIMEOUT_MS = 60_000;

const AppLockContext = createContext<AppLockContextType | undefined>(undefined);

export const AppLockProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const { isAuthenticated, loading: authLoading } = useAuth();
  const [lockEnabled, setLockEnabled] = useState(false);
  const [biometricEnabled, setBiometricEnabled] = useState(false);
  const [locked, setLocked] = useState(false);
  const [autoPrompt, setAutoPrompt] = useState(true);
  const [inBackground, setInBackground] = useState(false);
  const [loading, setLoading] = useState(true);
  const backgroundedAt = useRef<number | null>(null);

  // Load the config, then follow every change made through lib/appLock (PIN set,
  // cleared by logout, biometrics toggled).
  useEffect(() => {
    let active = true;
    const read = async (initial: boolean) => {
      let pinSet: boolean;
      let bio = false;
      try {
        [pinSet, bio] = await Promise.all([isPinSet(), isBiometricEnabled()]);
      } catch {
        // Fail closed: if storage can't be read we can't rule out a PIN. The
        // password login on the lock screen is always the way out.
        pinSet = true;
      }
      if (!active) return;
      setLockEnabled(pinSet);
      setBiometricEnabled(bio);
      if (initial) {
        setLocked(pinSet);
        setLoading(false);
      }
    };
    read(true);
    const unsubscribe = onLockConfigChange(() => read(false));
    return () => {
      active = false;
      unsubscribe();
    };
  }, []);

  // No session means nothing to lock. Clearing the flag here also means a password
  // login goes straight in, instead of asking for the PIN right afterwards.
  useEffect(() => {
    if (!loading && !authLoading && !isAuthenticated) setLocked(false);
  }, [loading, authLoading, isAuthenticated]);

  const unlockWithPin = useCallback(async (pin: string) => {
    const result = await verifyPin(pin);
    if (result.status === 'ok') setLocked(false);
    return result;
  }, []);

  const unlockWithBiometric = useCallback(async () => {
    const result = await authenticateBiometric();
    if (result.success) {
      await resetPinAttempts().catch(() => {});
      setLocked(false);
    }
    return result;
  }, []);

  const lockNow = useCallback(() => {
    if (!lockEnabled) return;
    Keyboard.dismiss();
    setAutoPrompt(false);
    setLocked(true);
  }, [lockEnabled]);

  // Re-lock when returning after being away longer than the timeout. A killed app
  // re-locks through the config effect above, so an in-memory timestamp is enough.
  useEffect(() => {
    const onChange = (next: AppStateStatus) => {
      if (next !== 'active') {
        backgroundedAt.current ??= Date.now();
        setInBackground(true);
        return;
      }
      const since = backgroundedAt.current;
      backgroundedAt.current = null;
      if (lockEnabled && isAuthenticated && since !== null) {
        const away = Date.now() - since;
        // Negative = the clock was moved back while we were away; don't trust it.
        if (away > LOCK_TIMEOUT_MS || away < 0) {
          Keyboard.dismiss();
          setAutoPrompt(true);
          setLocked(true);
        }
      }
      setInBackground(false);
    };
    const sub = AppState.addEventListener('change', onChange);
    return () => sub.remove();
  }, [lockEnabled, isAuthenticated]);

  const isLocked = isAuthenticated && lockEnabled && locked;

  return (
    <AppLockContext.Provider
      value={{
        lockEnabled,
        isLocked,
        isCovered: isLocked || (isAuthenticated && lockEnabled && inBackground),
        autoPrompt,
        loading,
        unlockWithPin,
        unlockWithBiometric,
        biometricEnabled,
        lockNow,
      }}
    >
      {children}
    </AppLockContext.Provider>
  );
};

export const useAppLock = () => {
  const context = useContext(AppLockContext);
  if (context === undefined) {
    throw new Error('useAppLock must be used within an AppLockProvider');
  }
  return context;
};
