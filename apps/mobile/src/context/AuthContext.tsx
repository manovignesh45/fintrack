import React, { createContext, useContext, useState, useEffect, useCallback } from 'react';
import * as SecureStore from 'expo-secure-store';
import type { User } from '@fintrack/shared';
import { tokenCache, setOnUnauthorized, authApi, setApiLedgerId } from '../api/client';
import AsyncStorage from '@react-native-async-storage/async-storage';
import { adoptLegacyPin, clearPin, isPinSet, reconcilePinOwner } from '../lib/appLock';

interface AuthContextType {
  user: User | null;
  token: string | null;
  login: (user: User, token: string, refreshToken?: string) => Promise<void>;
  /** Set by a password login when this device has no PIN yet: offer to create one. */
  offerPinSetup: boolean;
  /** Pass { clearLock: true } for an explicit user logout so the device PIN /
   *  biometric is removed too. Transient/401 logouts keep the lock configured. */
  logout: (opts?: { clearLock?: boolean }) => Promise<void>;
  isAuthenticated: boolean;
  loading: boolean;
  editMode: boolean;
  setEditMode: (v: boolean) => void;
  updatePreferences: (partial: Record<string, any>) => void;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

export const AuthProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [user, setUser] = useState<User | null>(null);
  const [token, setToken] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [editMode, setEditMode] = useState(true);
  const [offerPinSetup, setOfferPinSetup] = useState(false);

  const logout = useCallback(async (opts?: { clearLock?: boolean }) => {
    setUser(null);
    setToken(null);
    setApiLedgerId(null);
    // End the session on the server too. Best effort: offline sign-out must work.
    const refreshToken = tokenCache.getRefresh();
    if (refreshToken) authApi.logout(refreshToken).catch(() => {});
    await tokenCache.clear();
    await AsyncStorage.removeItem('fintrack_ledger_id');
    // Only an explicit user logout wipes the device-local PIN/biometric. A
    // transient startup failure or an automatic 401 keeps it configured so the
    // user can unlock again on the next launch / re-login.
    if (opts?.clearLock) {
      await clearPin();
    }
  }, []);

  useEffect(() => {
    setOnUnauthorized(() => {
      logout();
    });
  }, [logout]);

  useEffect(() => {
    const loadAuth = async () => {
      try {
        const savedToken = await tokenCache.load();
        const savedUserStr = await SecureStore.getItemAsync('fintrack_user');

        if (!savedToken || !savedUserStr) {
          return;
        }

        // Restore the session from the cached user immediately so the app opens
        // (and the PIN / biometric lock screen appears) even when the backend is
        // cold-starting or the device is offline. Validation happens in the
        // background below.
        let cachedUser: User;
        try {
          cachedUser = JSON.parse(savedUserStr);
        } catch {
          // Corrupt cache — clear everything and fall through to login.
          await logout({ clearLock: true });
          return;
        }
        await adoptLegacyPin(cachedUser.id).catch(() => {});
        setUser(cachedUser);
        setToken(savedToken);
        // Unconditional: a prior session in this app run may have left
        // editMode stale, so always resolve it (defaulting true) rather
        // than only overwriting when the preference key is present.
        setEditMode(cachedUser.preferences?.editMode ?? true);

        // Background validation. A genuine 401 fires the global onUnauthorized
        // handler (-> logout), clearing the invalid session. Network/timeout
        // errors are swallowed so a slow backend never signs the user out.
        authApi
          .me()
          .then((freshUser) => {
            // A newer login may have replaced this session while the request
            // was in flight — don't clobber it with the stale result.
            // (The token may differ simply because it was just refreshed.)
            if (!tokenCache.get() || freshUser.id !== cachedUser.id) return;
            SecureStore.setItemAsync('fintrack_user', JSON.stringify(freshUser)).catch(() => {});
            setUser(freshUser);
            setEditMode(freshUser.preferences?.editMode ?? true);
          })
          .catch(() => {
            // Keep the cached session on transient failures.
          });
      } catch {
        // Failed to load auth state
      } finally {
        setLoading(false);
      }
    };

    loadAuth();
  }, [logout]);

  const updatePreferences = (partial: Record<string, any>) => {
    setUser((prev) => {
      if (!prev) return prev;
      const updatedUser = { ...prev, preferences: { ...prev.preferences, ...partial } };
      SecureStore.setItemAsync('fintrack_user', JSON.stringify(updatedUser)).catch(console.error);
      return updatedUser;
    });
    authApi.updatePreferences(partial).catch(console.error);
  };

  const handleSetEditMode = (v: boolean) => {
    setEditMode(v);
    updatePreferences({ editMode: v });
  };

  const login = async (newUser: User, newToken: string, refreshToken?: string) => {
    // Populate the token cache FIRST. The api client reads the token from
    // tokenCache (in-memory), and LedgerContext fires /ledgers as soon as the
    // `token` state changes. If we flipped state before setting the cache, that
    // request would go out with the previous (or empty) token and 401.
    await tokenCache.set(newToken, refreshToken);
    // A freshly logged-in user must NOT inherit the previous user's active
    // ledger — sending it would 403 as "you do not own this ledger".
    setApiLedgerId(null);
    await AsyncStorage.removeItem('fintrack_ledger_id');
    await SecureStore.setItemAsync('fintrack_user', JSON.stringify(newUser));
    if (newUser.preferences?.theme) {
      await SecureStore.setItemAsync('fintrack-theme', newUser.preferences.theme);
    }
    // Drop a PIN left behind by a different user before this session goes live.
    try {
      await reconcilePinOwner(newUser.id);
      setOfferPinSetup(!(await isPinSet()));
    } catch {
      // Storage trouble must not block a valid password login.
      await clearPin().catch(() => {});
      setOfferPinSetup(false);
    }
    // Now activate the session — LedgerContext fetches with the token in place.
    setUser(newUser);
    setToken(newToken);
    // Unconditional (see comment in loadAuth above): a previous user's
    // session in this app run must not leak its editMode into this login.
    setEditMode(newUser.preferences?.editMode ?? true);
  };

  return (
    <AuthContext.Provider
      value={{
        user,
        token,
        login,
        offerPinSetup,
        logout,
        isAuthenticated: !!token,
        loading,
        editMode,
        setEditMode: handleSetEditMode,
        updatePreferences,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
};

export const useAuth = () => {
  const context = useContext(AuthContext);
  if (context === undefined) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return context;
};
