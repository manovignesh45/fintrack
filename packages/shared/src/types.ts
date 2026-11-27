export type AccountType = 'ASSET' | 'LIABILITY';
export type TxNature = 'INCOME' | 'EXPENSE' | 'TRANSFER' | 'EMI_PAYMENT' | 'LOAN_DISBURSEMENT';

export interface User {
  id: number;
  username: string;
  role: 'admin' | 'superadmin' | 'user';
  preferences?: Record<string, any>;
  created_at: string;
  updated_at: string;
}

export interface Ledger {
  id: number;
  user_id: number;
  name: string;
  created_at: string;
  updated_at: string;
}

export interface AuthResponse {
  token: string;
  /** Only returned when logging in with remember_device. */
  refresh_token?: string;
  user: User;
}

export interface Account {
  id: number;
  ledger_id: number;
  name: string;
  type: AccountType;
  initial_balance: number;
  current_balance: number;
  total_disbursed: number;
  interest_rate: number;
  is_active: boolean;
  created_at: string;
}

export interface Category {
  id: number;
  ledger_id: number;
  name: string;
  nature: TxNature;
  created_at: string;
  sub_categories?: SubCategory[];
}

export interface SubCategory {
  id: number;
  category_id: number;
  ledger_id: number;
  name: string;
  created_at: string;
}

export interface PaymentMethod {
  id: number;
  ledger_id: number;
  name: string;
  created_at: string;
}

export interface Tag {
  id: number;
  ledger_id: number;
  name: string;
  color?: string;
  created_at: string;
}

export interface Transaction {
  id: number;
  ledger_id: number;
  title: string;
  amount: number;
  nature: TxNature;
  source_account_id: number;
  target_account_id?: number;
  sub_category_id?: number;
  payment_method_id?: number;
  notes?: string;
  principal_amount: number;
  interest_amount: number;
  transaction_date: string;
  warranty_until?: string;
  warranty_notes?: string;
  tags?: Tag[];
  created_at: string;
}

export interface TransactionTemplate {
  id: number;
  ledger_id: number;
  title: string;
  amount: number;
  nature: TxNature;
  source_account_id: number;
  target_account_id?: number;
  sub_category_id?: number;
  payment_method_id?: number;
  principal_amount: number;
  interest_amount: number;
  created_at: string;
}

/** How the latest income/expense transaction with the same title was classified. */
export interface QuickNoteSuggestion {
  nature: TxNature;
  source_account_id: number;
  category_id?: number;
  category_name?: string;
  sub_category_id?: number;
  sub_category_name?: string;
  payment_method_id?: number;
  payment_method_name?: string;
}

/**
 * A rough "name + amount" jotting captured on the spot. Not a transaction: it
 * affects no balance or report until it is converted into one.
 */
export interface QuickNote {
  id: number;
  ledger_id: number;
  title: string;
  /** 0 means the amount was not noted. */
  amount: number;
  /** `YYYY-MM-DD` */
  note_date: string;
  client_id?: string;
  created_at: string;
  suggestion?: QuickNoteSuggestion;
}

export interface QuickNoteInput {
  title: string;
  amount: number;
  note_date: string;
  /** Idempotency key: a note re-sent with the same id is not saved twice. */
  client_id?: string;
}

// --- AI assistant ---

/** One plain-text turn of the assistant chat, as sent to the server. */
export interface AssistantMessage {
  role: 'user' | 'assistant';
  content: string;
}

/**
 * A transaction the assistant proposes. The assistant never saves it: the app
 * shows it and saves it only when the user confirms. `ledger_id` is the ledger
 * it was drafted for, which may not be the active one. `*_name` fields are for
 * display.
 */
export interface AssistantDraft {
  ledger_id: number;
  ledger_name: string;
  title: string;
  amount: number;
  nature: TxNature;
  source_account_id: number;
  source_account_name: string;
  target_account_id?: number;
  target_account_name?: string;
  category_id?: number;
  category_name?: string;
  sub_category_id?: number;
  sub_category_name?: string;
  payment_method_id?: number;
  payment_method_name?: string;
  notes?: string;
  principal_amount: number;
  interest_amount: number;
  /** `YYYY-MM-DD` */
  transaction_date: string;
}

export interface AssistantChatResponse {
  reply: string;
  drafts: AssistantDraft[];
}

export interface AssistantStatus {
  /** False when the server has no API key or this user is not allowed; `reason` says which. */
  enabled: boolean;
  reason?: string;
  model?: string;
}

export interface TransactionSuggestion {
  title: string;
  amount?: number;
  nature: TxNature;
  source_account_id?: number;
  target_account_id?: number;
  category_id?: number;
  sub_category_id?: number;
  payment_method_id?: number;
  principal_amount?: number;
  interest_amount?: number;
  is_template?: boolean;
  frequency: number;
  last_used: string;
}


export type CommitmentStatusValue = 'PAID' | 'DUE' | 'INACTIVE' | 'REFERENCE';

/** A fixed obligation that recurs every month (EMI, bill, subscription, chit fund). */
export interface Commitment {
  id: number;
  ledger_id: number;
  name: string;
  amount: number;
  nature: TxNature;
  due_day: number;
  source_account_id?: number;
  target_account_id?: number;
  sub_category_id?: number;
  payment_method_id?: number;
  principal_amount: number;
  interest_amount: number;
  notes?: string;
  is_active: boolean;
  /** No due date and never paid in the app; only counted in the monthly total. */
  is_reference: boolean;
  start_month?: string;
  end_month?: string;
  sort_order: number;
  created_at: string;
  updated_at: string;
}

export interface CommitmentPayment {
  id: number;
  ledger_id: number;
  commitment_id: number;
  period: string;
  transaction_id?: number;
  amount: number;
  paid_on: string;
  created_at: string;
}

/** A commitment resolved against a specific month. */
export interface CommitmentStatus extends Commitment {
  status: CommitmentStatusValue;
  /** Empty for a reference-only commitment. */
  due_date: string;
  payment_method_name?: string;
  payment?: CommitmentPayment;
}

export interface CommitmentsMonthResponse {
  month: string;
  total: number;
  paid_total: number;
  due_total: number;
  /** Reference-only commitments. total = paid_total + due_total + others_total. */
  others_total: number;
  items: CommitmentStatus[];
}

/** Body for creating/updating a commitment. */
export interface CommitmentInput {
  name: string;
  amount: number;
  nature: TxNature;
  due_day: number;
  source_account_id: number;
  target_account_id?: number | null;
  sub_category_id?: number | null;
  payment_method_id?: number | null;
  principal_amount: number;
  interest_amount: number;
  notes?: string;
  is_active?: boolean;
  is_reference?: boolean;
  start_month?: string | null;
  end_month?: string | null;
  sort_order?: number;
}

export interface PayCommitmentInput {
  month: string;
  amount?: number;
  transaction_date?: string;
  notes?: string;
}

export interface TallyResponse {
  account_id: number;
  account_name: string;
  calculated_balance: number;
  actual_balance: number;
  difference: number;
}

export interface SummaryResponse {
  month: string;
  total_income: number;
  total_expense: number;
  total_emi: number;
  total_loan: number;
  net_flow: number;
}

export interface SubCategoryBreakdown {
  sub_category_id: number;
  sub_category_name: string;
  total: number;
}

export interface CategoryBreakdown {
  category_id: number;
  category_name: string;
  total: number;
  sub_categories: SubCategoryBreakdown[];
}

export interface LoginReq {
  username?: string;
  password?: string;
  remember_device?: boolean;
}

export interface RegisterReq {
  username?: string;
  password?: string;
}

export interface TransactionFormData {
  title: string;
  amount: string;
  nature: TxNature;
  source_account_id: string;
  target_account_id: string;
  sub_category_id: string;
  payment_method_id: string;
  notes: string;
  principal_amount: string;
  interest_amount: string;
  transaction_date: string;
  warranty_until?: string;
  warranty_notes?: string;
  tag_ids?: number[];
}

export interface FilterState {
  search: string;
  nature: TxNature | '';
  category_id: string;
  sub_category_id: string;
  date_from: string;
  date_to: string;
  datePreset: string;
  tag_id?: string;
}
