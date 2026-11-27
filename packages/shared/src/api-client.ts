import type {
  Account,
  Category,
  Transaction,
  TransactionTemplate,
  TransactionSuggestion,
  TallyResponse,
  SummaryResponse,
  CategoryBreakdown,
  TxNature,
  AuthResponse,
  LoginReq,
  RegisterReq,
  PaymentMethod,
  User,
  CommitmentsMonthResponse,
  CommitmentStatus,
  Commitment,
  CommitmentInput,
  PayCommitmentInput,
  Tag,
  QuickNote,
  QuickNoteInput,
  AssistantMessage,
  AssistantDraft,
  AssistantChatResponse,
  AssistantStatus,
} from './types';
import { assistantDraftToTransaction } from './assistant';

export interface ApiClientConfig {
  baseUrl: string;
  getToken: () => string | null;
  getLedgerId: () => string | null;
  onUnauthorized: () => void;
  /**
   * Called when a request made with `failedToken` gets a 401. Resolve true once
   * getToken() returns a newer token (the request is retried once), false if the
   * session is over, or reject if that could not be determined (e.g. offline), in
   * which case the user stays signed in.
   */
  refreshSession?: (failedToken: string) => Promise<boolean>;
}

/** Their 401s mean "wrong credentials", not "your session expired". */
const PUBLIC_AUTH_URLS = ['/login', '/register', '/reset-password', '/refresh', '/logout'];

/** The server rejected the credentials or session (HTTP 401). */
export class UnauthorizedError extends Error {}

export function createApiClient(config: ApiClientConfig) {
  const { baseUrl, getToken, getLedgerId, onUnauthorized, refreshSession } = config;

  async function request<T>(url: string, options?: RequestInit, isRetry = false): Promise<T> {
    const token = getToken();
    const ledgerId = getLedgerId();
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      'Cache-Control': 'no-cache, no-store, must-revalidate',
      'Pragma': 'no-cache',
      'Expires': '0',
      'User-Agent': 'FintrackMobileApp/1.0.0',
    };

    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
    }
    if (ledgerId) {
      headers['X-Ledger-Id'] = ledgerId;
    }

    if (options?.headers) {
      Object.assign(headers, options.headers);
    }

    const res = await fetch(baseUrl + url, {
      ...options,
      headers,
    });

    if (res.status === 401) {
      if (PUBLIC_AUTH_URLS.includes(url)) {
        const err = await res.json().catch(() => null);
        throw new UnauthorizedError(err?.error || 'Invalid credentials');
      }
      // Auth is checked before a request does anything, so retrying is safe.
      if (token && !isRetry && refreshSession && (await refreshSession(token))) {
        return request<T>(url, options, true);
      }
      // Ignore a late 401 for a session that has since been replaced.
      if (getToken() === token) onUnauthorized();
      throw new UnauthorizedError('Invalid credentials or unauthorized');
    }

    if (!res.ok) {
      const err = await res.json().catch(() => ({ error: res.statusText }));
      throw new Error(err.error || 'Request failed');
    }
    if (res.status === 204) return undefined as T;
    return res.json();
  }

  const authApi = {
    me: () => request<User>('/me'),
    login: (data: LoginReq) =>
      request<AuthResponse>('/login', { method: 'POST', body: JSON.stringify(data) }),
    refresh: (refreshToken: string) =>
      request<AuthResponse>('/refresh', { method: 'POST', body: JSON.stringify({ refresh_token: refreshToken }) }),
    logout: (refreshToken: string) =>
      request<void>('/logout', { method: 'POST', body: JSON.stringify({ refresh_token: refreshToken }) }),
    register: (data: RegisterReq) =>
      request<AuthResponse>('/register', { method: 'POST', body: JSON.stringify(data) }),
    resetPassword: (data: any) =>
      request<{ message: string }>('/reset-password', { method: 'POST', body: JSON.stringify(data) }),
    updatePreferences: (preferences: Record<string, any>) =>
      request<{ preferences: Record<string, any> }>('/users/me/preferences', { method: 'PUT', body: JSON.stringify({ preferences }) }),
  };

  const adminApi = {
    listUsers: () => request<any[]>('/admin/users'),
    resetPassword: (data: { user_id: number; temp_password: string }) =>
      request<{ message: string }>('/admin/users/reset-password', { method: 'POST', body: JSON.stringify(data) }),
    deleteUser: (id: number) =>
      request<void>(`/admin/users/${id}`, { method: 'DELETE' }),
  };

  const ledgersApi = {
    list: () => request<import('./types').Ledger[]>('/ledgers'),
    create: (data: { name: string }) =>
      request<import('./types').Ledger>('/ledgers', { method: 'POST', body: JSON.stringify(data) }),
  };

  const importApi = {
    uploadCsv: (file: File) => {
      const formData = new FormData();
      formData.append('file', file);
      // For FormData, we must delete the content-type header so fetch sets the correct boundary
      const headers: Record<string, string> = { 'X-Ledger-Id': getLedgerId() || '' };
      const token = getToken();
      if (token) {
        headers['Authorization'] = `Bearer ${token}`;
      }
      return fetch(baseUrl + '/import/csv', {
        method: 'POST',
        headers,
        body: formData,
      }).then(async (res) => {
        if (!res.ok) {
          const err = await res.json().catch(() => ({ error: res.statusText }));
          throw new Error(err.error || 'Import failed');
        }
        return res.json();
      });
    },
  };

  const accountsApi = {
    list: (params?: { type?: 'ASSET' | 'LIABILITY' }) => {
      const qs = params?.type ? `?type=${params.type}` : '';
      return request<Account[]>(`/accounts${qs}`);
    },
    get: (id: number, params?: { date_before?: string; date_to?: string }) => {
      let url = `/accounts/${id}`;
      if (params) {
        const parts: string[] = [];
        if (params.date_before) parts.push(`date_before=${encodeURIComponent(params.date_before)}`);
        if (params.date_to) parts.push(`date_to=${encodeURIComponent(params.date_to)}`);
        if (parts.length > 0) {
          url += `?${parts.join('&')}`;
        }
      }
      return request<Account>(url);
    },
    create: (data: { name: string; type: string; initial_balance: number; interest_rate: number }) =>
      request<Account>('/accounts', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: { name?: string; is_active?: boolean; interest_rate?: number }) =>
      request<Account>(`/accounts/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/accounts/${id}`, { method: 'DELETE' }),
  };

  const categoriesApi = {
    list: (params?: { nature?: string }) => {
      let url = '/categories';
      if (params?.nature) {
        url += `?nature=${encodeURIComponent(params.nature)}`;
      }
      return request<Category[]>(url);
    },
    create: (data: { name: string; nature: string }) =>
      request<Category>('/categories', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: { name: string }) =>
      request<Category>(`/categories/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/categories/${id}`, { method: 'DELETE' }),
    createSub: (categoryId: number, data: { name: string }) =>
      request<Category>(`/categories/${categoryId}/subcategories`, {
        method: 'POST',
        body: JSON.stringify(data),
      }),
    updateSub: (categoryId: number, subId: number, data: { name: string }) =>
      request<Category>(`/categories/${categoryId}/subcategories/${subId}`, {
        method: 'PUT',
        body: JSON.stringify(data),
      }),
    deleteSub: (categoryId: number, subId: number) =>
      request<void>(`/categories/${categoryId}/subcategories/${subId}`, {
        method: 'DELETE',
      }),
  };

  const paymentMethodsApi = {
    list: () => request<PaymentMethod[]>('/payment-methods'),
    create: (data: { name: string }) =>
      request<PaymentMethod>('/payment-methods', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: { name: string }) =>
      request<PaymentMethod>(`/payment-methods/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/payment-methods/${id}`, { method: 'DELETE' }),
  };

  const tagsApi = {
    list: () => request<Tag[]>('/tags'),
    create: (data: { name: string; color?: string }) =>
      request<Tag>('/tags', { method: 'POST', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/tags/${id}`, { method: 'DELETE' }),
    suggestions: (q?: string) => {
      const qs = q ? `?q=${encodeURIComponent(q)}` : '';
      return request<Tag[]>(`/tags/suggestions${qs}`);
    },
  };

  const transactionsApi = {
    list: (params?: Record<string, string>) => {
      let qs = '';
      if (params && Object.keys(params).length > 0) {
        qs = '?' + Object.entries(params)
          .map(([key, value]) => `${encodeURIComponent(key)}=${encodeURIComponent(value)}`)
          .join('&');
      }
      return request<Transaction[]>(`/transactions${qs}`);
    },
    suggestions: (q?: string) => {
      const qs = q ? `?q=${encodeURIComponent(q)}` : '';
      return request<TransactionSuggestion[]>(`/transactions/suggestions${qs}`);
    },
    get: (id: number) => request<Transaction>(`/transactions/${id}`),
    /** `quick_note_id` converts that quick note: it is removed when the transaction is saved. */
    create: (data: Omit<Transaction, 'id' | 'created_at' | 'ledger_id' | 'tags'> & { tag_ids?: number[]; quick_note_id?: number }) =>
      request<Transaction>('/transactions', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: Omit<Transaction, 'id' | 'created_at' | 'ledger_id' | 'tags'> & { tag_ids?: number[] }) =>
      request<Transaction>(`/transactions/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/transactions/${id}`, { method: 'DELETE' }),
  };

  const quickNotesApi = {
    list: () => request<QuickNote[]>('/quick-notes'),
    /** Saves one or many notes and returns the ledger's full, refreshed list. */
    create: (notes: QuickNoteInput[]) =>
      request<QuickNote[]>('/quick-notes', { method: 'POST', body: JSON.stringify({ notes }) }),
    delete: (id: number) =>
      request<void>(`/quick-notes/${id}`, { method: 'DELETE' }),
  };

  const assistantApi = {
    status: () => request<AssistantStatus>('/assistant/status'),
    /** `messages` is the whole conversation so far; `today` is the local date, `YYYY-MM-DD`. */
    chat: (messages: AssistantMessage[], today: string) =>
      request<AssistantChatResponse>('/assistant/chat', {
        method: 'POST',
        body: JSON.stringify({ messages, today }),
      }),
    /** Saves a confirmed draft into the ledger it was drafted for, even if another ledger is active. */
    saveDraft: (draft: AssistantDraft) =>
      request<Transaction>('/transactions', {
        method: 'POST',
        headers: { 'X-Ledger-Id': String(draft.ledger_id) },
        body: JSON.stringify(assistantDraftToTransaction(draft)),
      }),
  };

  const templatesApi = {
    list: () => request<TransactionTemplate[]>('/templates'),
    get: (id: number) => request<TransactionTemplate>(`/templates/${id}`),
    create: (data: Omit<TransactionTemplate, 'id' | 'created_at' | 'ledger_id'>) =>
      request<TransactionTemplate>('/templates', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: Omit<TransactionTemplate, 'id' | 'created_at' | 'ledger_id'>) =>
      request<TransactionTemplate>(`/templates/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/templates/${id}`, { method: 'DELETE' }),
    execute: (id: number) =>
      request<Transaction>(`/templates/${id}/execute`, { method: 'POST' }),
  };

  const commitmentsApi = {
    /** month is `YYYY-MM`; omit for the current month. */
    list: (month?: string) =>
      request<CommitmentsMonthResponse>(`/commitments${month ? `?month=${month}` : ''}`),
    get: (id: number) =>
      request<Commitment>(`/commitments/${id}`),
    create: (data: CommitmentInput) =>
      request<Commitment>('/commitments', { method: 'POST', body: JSON.stringify(data) }),
    update: (id: number, data: CommitmentInput) =>
      request<Commitment>(`/commitments/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
    delete: (id: number) =>
      request<void>(`/commitments/${id}`, { method: 'DELETE' }),
    pay: (id: number, data: PayCommitmentInput) =>
      request<CommitmentStatus>(`/commitments/${id}/pay`, { method: 'POST', body: JSON.stringify(data) }),
    unpay: (id: number, month: string) =>
      request<void>(`/commitments/${id}/pay?month=${month}`, { method: 'DELETE' }),
  };

  const tallyApi = {
    get: (accountId: number) => request<TallyResponse>(`/tally/${accountId}`),
    check: (accountId: number, actualBalance: number) =>
      request<TallyResponse>(`/tally/${accountId}`, {
        method: 'POST',
        body: JSON.stringify({ actual_balance: actualBalance }),
      }),
  };

  const summaryApi = {
    get: (month: string) => request<SummaryResponse>(`/summary?month=${month}`),
    getRange: (from: string, to: string) =>
      request<SummaryResponse[]>(`/summary/range?from=${from}&to=${to}`),
    getByCategory: (from: string, to: string, nature?: TxNature) =>
      request<CategoryBreakdown[]>(
        `/summary/by-category?from=${from}&to=${to}${nature ? `&nature=${nature}` : ''}`
      ),
  };

  return {
    authApi,
    ledgersApi,
    importApi,
    accountsApi,
    categoriesApi,
    paymentMethodsApi,
    tagsApi,
    transactionsApi,
    quickNotesApi,
    assistantApi,
    templatesApi,
    commitmentsApi,
    tallyApi,
    summaryApi,
    adminApi,
  };
}

export type ApiClient = ReturnType<typeof createApiClient>;
