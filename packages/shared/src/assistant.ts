import type { AssistantDraft, AssistantMessage, Transaction, TransactionFormData } from './types';

/** What the user did with a draft the assistant proposed. */
export type AssistantDraftStatus = 'pending' | 'saving' | 'saved' | 'discarded' | 'editing';

export interface AssistantDraftState {
  draft: AssistantDraft;
  status: AssistantDraftStatus;
  /** Set once saved. */
  transaction_id?: number;
  error?: string;
}

/** One bubble of the chat as the client keeps it. */
export interface AssistantTurn {
  id: string;
  role: 'user' | 'assistant';
  text: string;
  drafts?: AssistantDraftState[];
}

export const ASSISTANT_MESSAGE_MAX = 2000;

/** The body `POST /transactions` expects for a confirmed draft. */
export function assistantDraftToTransaction(
  draft: AssistantDraft,
): Omit<Transaction, 'id' | 'created_at' | 'ledger_id' | 'tags'> {
  return {
    title: draft.title,
    amount: draft.amount,
    nature: draft.nature,
    source_account_id: draft.source_account_id,
    target_account_id: draft.target_account_id,
    sub_category_id: draft.sub_category_id,
    payment_method_id: draft.payment_method_id,
    notes: draft.notes || undefined,
    principal_amount: draft.principal_amount,
    interest_amount: draft.interest_amount,
    transaction_date: draft.transaction_date,
  };
}

/** Prefills the transaction form so the user can adjust a draft before saving. */
export function assistantDraftToForm(draft: AssistantDraft): TransactionFormData {
  return {
    title: draft.title,
    amount: draft.amount.toString(),
    nature: draft.nature,
    source_account_id: draft.source_account_id.toString(),
    target_account_id: draft.target_account_id ? draft.target_account_id.toString() : '',
    sub_category_id: draft.sub_category_id ? draft.sub_category_id.toString() : '',
    payment_method_id: draft.payment_method_id ? draft.payment_method_id.toString() : '',
    notes: draft.notes ?? '',
    principal_amount: draft.principal_amount.toString(),
    interest_amount: draft.interest_amount.toString(),
    transaction_date: draft.transaction_date,
    warranty_until: '',
    warranty_notes: '',
    tag_ids: [],
  };
}

function draftNote(d: AssistantDraftState): string {
  const { draft } = d;
  const what = `draft "${draft.title}" ₹${draft.amount} (${draft.nature}, ${draft.transaction_date}, ledger ${draft.ledger_name})`;
  switch (d.status) {
    case 'saved':
      return `[app] The user saved the ${what} as transaction #${d.transaction_id ?? '?'}.`;
    case 'discarded':
      return `[app] The user discarded the ${what}.`;
    case 'editing':
      return `[app] The user opened the ${what} in the edit form to change it themselves.`;
    default:
      return `[app] The ${what} is still waiting for the user to save or discard it.`;
  }
}

/**
 * Turns the client-side conversation into what the server replays to the model.
 * Only text is sent. What became of each draft is passed along as `[app]` lines
 * at the top of the next user message, so the assistant knows whether its last
 * proposal was saved, discarded or is still open.
 */
export function buildAssistantHistory(turns: AssistantTurn[]): AssistantMessage[] {
  const out: AssistantMessage[] = [];
  let notes: string[] = [];
  for (const turn of turns) {
    if (turn.role === 'assistant') {
      out.push({ role: 'assistant', content: turn.text });
      for (const d of turn.drafts ?? []) notes.push(draftNote(d));
    } else {
      out.push({ role: 'user', content: notes.length ? `${notes.join('\n')}\n\n${turn.text}` : turn.text });
      notes = [];
    }
  }
  return out;
}
