import { createApiClient, UnauthorizedError } from '@fintrack/shared';
import * as SecureStore from 'expo-secure-store';

const BASE_URL = process.env.EXPO_PUBLIC_API_BASE_URL || 'https://api.fintrack.devnerds.cloud/api';

let onUnauthorizedCallback: (() => void) | null = null;
let currentLedgerId: string | null = null;

export function setOnUnauthorized(cb: () => void) {
  onUnauthorizedCallback = cb;
}

export function setApiLedgerId(id: string | null) {
  currentLedgerId = id;
}

const client = createApiClient({
  baseUrl: BASE_URL,
  getToken: () => {
    // SecureStore is sync-ish on native but we need sync access here.
    // We cache the token in memory after loading from SecureStore.
    return tokenCache.get();
  },
  getLedgerId: () => currentLedgerId,
  refreshSession: (failedToken) => refreshSession(failedToken),
  onUnauthorized: () => {
    tokenCache.clear();
    currentLedgerId = null;
    onUnauthorizedCallback?.();
  },
});

let refreshInFlight: Promise<boolean> | null = null;

/**
 * Renew an expired access token with the device's refresh token. Concurrent 401s
 * share one refresh. Rejects on network/server errors so being offline never
 * signs the user out.
 */
function refreshSession(failedToken: string): Promise<boolean> {
  const current = tokenCache.get();
  if (current !== failedToken) return Promise.resolve(!!current); // already renewed
  const refreshToken = tokenCache.getRefresh();
  if (!refreshToken) return Promise.resolve(false);

  refreshInFlight ??= (async () => {
    try {
      const res = await client.authApi.refresh(refreshToken);
      // Signed out (or in as someone else) while waiting: drop the result.
      if (tokenCache.getRefresh() !== refreshToken) return false;
      await tokenCache.setAccess(res.token);
      return true;
    } catch (err) {
      if (err instanceof UnauthorizedError) return false;
      throw err;
    } finally {
      refreshInFlight = null;
    }
  })();
  return refreshInFlight;
}

// In-memory token cache backed by SecureStore
class TokenCache {
  private token: string | null = null;
  private refreshToken: string | null = null;
  private loaded = false;

  async load(): Promise<string | null> {
    try {
      this.token = await SecureStore.getItemAsync('fintrack_token');
      this.refreshToken = await SecureStore.getItemAsync('fintrack_refresh_token');
    } catch {
      this.token = null;
      this.refreshToken = null;
    }
    this.loaded = true;
    return this.token;
  }

  get(): string | null {
    return this.token;
  }

  getRefresh(): string | null {
    return this.refreshToken;
  }

  /** Start a session. Servers without device sessions send no refresh token. */
  async set(token: string, refreshToken?: string) {
    this.token = token;
    this.refreshToken = refreshToken ?? null;
    await SecureStore.setItemAsync('fintrack_token', token);
    if (refreshToken) {
      await SecureStore.setItemAsync('fintrack_refresh_token', refreshToken);
    } else {
      await SecureStore.deleteItemAsync('fintrack_refresh_token');
    }
  }

  /** Replace only the access token, after a refresh. */
  async setAccess(token: string) {
    this.token = token;
    await SecureStore.setItemAsync('fintrack_token', token);
  }

  async clear() {
    this.token = null;
    this.refreshToken = null;
    await SecureStore.deleteItemAsync('fintrack_token');
    await SecureStore.deleteItemAsync('fintrack_refresh_token');
    await SecureStore.deleteItemAsync('fintrack_user');
  }

  isLoaded() {
    return this.loaded;
  }
}

export const tokenCache = new TokenCache();

export const authApi = client.authApi;
export const accountsApi = client.accountsApi;
export const categoriesApi = client.categoriesApi;
export const transactionsApi = client.transactionsApi;
export const templatesApi = client.templatesApi;
export const quickNotesApi = client.quickNotesApi;
export const tallyApi = client.tallyApi;
export const summaryApi = client.summaryApi;
export const ledgersApi = client.ledgersApi;
export const paymentMethodsApi = client.paymentMethodsApi;
export const commitmentsApi = client.commitmentsApi;
export const tagsApi = client.tagsApi;
