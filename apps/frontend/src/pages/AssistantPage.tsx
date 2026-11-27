import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  ASSISTANT_MESSAGE_MAX,
  assistantDraftToForm,
  buildAssistantHistory,
  localDateString,
  type AssistantDraft,
  type AssistantDraftState,
  type AssistantStatus,
  type AssistantTurn,
} from '@fintrack/shared';
import { assistantApi } from '../api/client';
import { useAuth } from '../context/AuthContext';
import { useLedgers } from '../context/LedgerContext';
import { invalidateCache } from '../hooks/useCachedList';
import { useDictation, useReadAloud } from '../hooks/useSpeech';

const rupees = (n: number) => `₹${n.toLocaleString('en-IN')}`;

/** Language the mic listens in and replies are read in. */
const VOICE_LANG = 'en-IN';
const READ_ALOUD_KEY = 'fintrack_assistant_read_aloud';

const EXAMPLES = [
  'Lunch 250 gpay',
  'How much did I spend this month?',
  'Top 5 expense categories last month',
  "What's still due this month?",
];

const NATURE_LABEL: Record<string, string> = {
  INCOME: 'Income',
  EXPENSE: 'Expense',
  EMI_PAYMENT: 'EMI',
  LOAN_DISBURSEMENT: 'Loan',
  TRANSFER: 'Transfer',
};

function formatDate(date: string, today: string): string {
  if (date === today) return 'Today';
  const d = new Date(`${date}T00:00:00`);
  if (Number.isNaN(d.getTime())) return date;
  return d.toLocaleDateString('en-IN', { day: 'numeric', month: 'short', year: 'numeric' });
}

// The conversation is kept outside the component, per user, and mirrored to
// sessionStorage. A request or a save that is still running when the user
// leaves this page (for example to edit a draft) finishes into this store, so
// the reply is there on return and a saved draft never shows Save again.
interface Chat {
  turns: AssistantTurn[];
  sending: boolean;
  error: string;
}

const chats = new Map<string, Chat>();
/** Last known availability, so coming back to the page does not flash a loading line. */
let lastStatus: AssistantStatus | null = null;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function loadTurns(key: string): AssistantTurn[] {
  try {
    const turns = JSON.parse(sessionStorage.getItem(key) ?? '[]') as AssistantTurn[];
    // Only a full reload gets here with a save still marked in flight, and then
    // nobody knows whether it reached the server. Say so rather than offering a
    // plain Save that could record it twice.
    return turns.map((t) => ({
      ...t,
      drafts: t.drafts?.map((d) =>
        d.status === 'saving'
          ? { ...d, status: 'pending' as const, error: 'The page reloaded while this was saving. Check Transactions before saving it again.' }
          : d,
      ),
    }));
  } catch {
    return [];
  }
}

function getChat(key: string): Chat {
  let chat = chats.get(key);
  if (!chat) {
    chat = { turns: loadTurns(key), sending: false, error: '' };
    chats.set(key, chat);
  }
  return chat;
}

function updateChat(key: string, patch: Partial<Chat> | ((chat: Chat) => Partial<Chat>)) {
  const chat = getChat(key);
  const next = { ...chat, ...(typeof patch === 'function' ? patch(chat) : patch) };
  chats.set(key, next);
  if (next.turns !== chat.turns) {
    try {
      sessionStorage.setItem(key, JSON.stringify(next.turns));
    } catch {
      // Storage full or unavailable: the chat simply does not survive a reload.
    }
  }
  listeners.forEach((listener) => listener());
}

export default function AssistantPage() {
  const navigate = useNavigate();
  const { user } = useAuth();
  const { activeLedger } = useLedgers();
  const storageKey = `fintrack_assistant_chat_${user?.id ?? 'anon'}`;

  const [status, setStatus] = useState<AssistantStatus | null>(lastStatus);
  const { turns, sending, error } = useSyncExternalStore(subscribe, () => getChat(storageKey));
  const [input, setInput] = useState('');
  const endRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);

  // Voice. Dictation only fills the message box: the user reads what was heard
  // and sends it themselves, so a mis-heard amount never goes out unseen.
  const dictationBase = useRef(''); // what was already typed when the mic was tapped
  const dictation = useDictation(VOICE_LANG, (heard) => {
    const base = dictationBase.current;
    setInput(`${base}${base && heard ? ' ' : ''}${heard}`.slice(0, ASSISTANT_MESSAGE_MAX));
  });
  const { supported: canReadAloud, speak, cancel: stopSpeaking } = useReadAloud(VOICE_LANG);
  const [readReplies, setReadReplies] = useState(() => {
    try {
      return localStorage.getItem(READ_ALOUD_KEY) === '1';
    } catch {
      return false;
    }
  });

  // Read a reply aloud once, when it arrives while this page is open. Replies
  // already on screen when the page opens are not read out again.
  const lastTurn = turns[turns.length - 1];
  const spokenTurnId = useRef(lastTurn?.id);
  useEffect(() => {
    if (!lastTurn || lastTurn.id === spokenTurnId.current) return;
    spokenTurnId.current = lastTurn.id;
    if (readReplies && lastTurn.role === 'assistant') speak(lastTurn.text);
  }, [lastTurn, readReplies, speak]);

  useEffect(() => {
    let cancelled = false;
    assistantApi
      .status()
      .then((s) => {
        lastStatus = s;
        if (!cancelled) setStatus(s);
      })
      .catch(() => {
        // Keep a known-good status through a blip; only report failure when there is none.
        if (!cancelled && !lastStatus) {
          setStatus({ enabled: false, reason: 'Could not reach the assistant. Check your connection and reload.' });
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    endRef.current?.scrollIntoView({ block: 'end' });
  }, [turns, sending, error]);

  /** Sends the conversation, whose last turn is the user's, and appends the reply. */
  const request = async (conversation: AssistantTurn[]) => {
    // Read from the store, not this render: it is the one flag a second
    // request (a fast double tap, or Retry) cannot race past.
    if (getChat(storageKey).sending) return;
    updateChat(storageKey, { sending: true, error: '' });
    try {
      const res = await assistantApi.chat(buildAssistantHistory(conversation), localDateString());
      updateChat(storageKey, (chat) => ({
        sending: false,
        turns: [
          ...chat.turns,
          {
            id: crypto.randomUUID(),
            role: 'assistant',
            text: res.reply,
            drafts: res.drafts.map((draft) => ({ draft, status: 'pending' as const })),
          },
        ],
      }));
    } catch (err) {
      updateChat(storageKey, {
        sending: false,
        error: err instanceof Error ? err.message : 'The assistant could not answer. Try again.',
      });
    } finally {
      inputRef.current?.focus();
    }
  };

  const send = (text: string) => {
    const trimmed = text.trim();
    if (!trimmed || getChat(storageKey).sending) return;
    dictation.stop();
    stopSpeaking();
    const next: AssistantTurn[] = [...turns, { id: crypto.randomUUID(), role: 'user', text: trimmed }];
    updateChat(storageKey, { turns: next });
    setInput('');
    void request(next);
  };

  const updateDraft = (turnId: string, index: number, patch: Partial<AssistantDraftState>) => {
    updateChat(storageKey, (chat) => ({
      turns: chat.turns.map((t) =>
        t.id === turnId ? { ...t, drafts: t.drafts?.map((d, i) => (i === index ? { ...d, ...patch } : d)) } : t,
      ),
    }));
  };

  const saveDraft = async (turnId: string, index: number, draft: AssistantDraft) => {
    const current = getChat(storageKey).turns.find((t) => t.id === turnId)?.drafts?.[index];
    if (current?.status !== 'pending') return; // already saving, saved or dismissed
    updateDraft(turnId, index, { status: 'saving', error: undefined });
    try {
      const saved = await assistantApi.saveDraft(draft);
      updateDraft(turnId, index, { status: 'saved', transaction_id: saved.id });
      invalidateCache('transaction');
      invalidateCache('summary:');
      invalidateCache('category-breakdown:');
      invalidateCache('accounts');
    } catch (err) {
      updateDraft(turnId, index, {
        status: 'pending',
        error: err instanceof Error ? `Not saved: ${err.message}` : 'Not saved. Try again.',
      });
    }
  };

  const editDraft = (turnId: string, index: number, draft: AssistantDraft) => {
    updateDraft(turnId, index, { status: 'editing' });
    navigate('/add', { state: { template: assistantDraftToForm(draft) } });
  };

  const clearChat = () => {
    stopSpeaking();
    updateChat(storageKey, { turns: [], error: '' });
    inputRef.current?.focus();
  };

  const toggleMic = () => {
    if (dictation.listening) {
      dictation.stop();
      return;
    }
    stopSpeaking(); // otherwise the mic hears the reply being read out
    dictationBase.current = input.trim();
    dictation.start();
  };

  const toggleReadReplies = () => {
    const next = !readReplies;
    setReadReplies(next);
    if (!next) stopSpeaking();
    try {
      localStorage.setItem(READ_ALOUD_KEY, next ? '1' : '0');
    } catch {
      // Preference just does not persist.
    }
  };

  if (!status) {
    return <p className="text-sm text-gray-500 dark:text-gray-400">Loading assistant…</p>;
  }

  if (!status.enabled) {
    return (
      <div className="space-y-3">
        <h2 className="text-lg font-semibold text-gray-800 dark:text-gray-200">Assistant</h2>
        <div className="bg-white dark:bg-gray-800 rounded-lg border border-gray-200 dark:border-gray-700 p-4">
          <p className="font-medium text-gray-800 dark:text-gray-200">The assistant is not available</p>
          <p className="text-sm text-gray-500 dark:text-gray-400 mt-1">{status.reason}</p>
        </div>
      </div>
    );
  }

  const today = localDateString();
  const lastIsUser = turns.length > 0 && turns[turns.length - 1].role === 'user';

  return (
    <div className="flex flex-col min-h-[calc(100dvh-10.5rem)] lg:min-h-[calc(100dvh-6.5rem)]">
      {/* Pinned like the message box below, so Read aloud and New chat stay in reach in a long chat. */}
      <div className="sticky top-0 z-10 -mx-4 -mt-4 px-4 pt-4 pb-3 flex items-center justify-between bg-gray-50 dark:bg-gray-900">
        <h2 className="text-lg font-semibold text-gray-800 dark:text-gray-200">Assistant</h2>
        <div className="flex items-center gap-4">
          {canReadAloud && (
            <button
              type="button"
              onClick={toggleReadReplies}
              aria-pressed={readReplies}
              title="Have the assistant's replies read out loud"
              className={`text-sm hover:underline ${readReplies ? 'text-blue-600 dark:text-blue-400 font-medium' : 'text-gray-500 dark:text-gray-400'}`}
            >
              {readReplies ? '🔊 Read aloud: On' : '🔈 Read aloud: Off'}
            </button>
          )}
          {turns.length > 0 && (
            <button
              type="button"
              onClick={clearChat}
              disabled={sending}
              className="text-sm text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-50"
            >
              New chat
            </button>
          )}
        </div>
      </div>

      <div className="flex-1 space-y-3" aria-live="polite">
        {turns.length === 0 && (
          <div className="pt-6 text-center">
            <p className="font-medium text-gray-700 dark:text-gray-300">Ask about your money, or jot a spend</p>
            <p className="text-sm text-gray-500 dark:text-gray-400 mt-1">
              I read your {activeLedger ? `${activeLedger.name} ledger` : 'ledger'} to answer, and I draft transactions for you to
              confirm. Nothing is saved until you tap Save.
            </p>
            <div className="mt-4 flex flex-wrap justify-center gap-2">
              {EXAMPLES.map((example) => (
                <button
                  key={example}
                  type="button"
                  onClick={() => send(example)}
                  className="px-3 py-1.5 text-sm rounded-full border border-gray-200 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-700 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-gray-700"
                >
                  {example}
                </button>
              ))}
            </div>
          </div>
        )}

        {turns.map((turn) =>
          turn.role === 'user' ? (
            <div key={turn.id} className="flex justify-end">
              <p className="max-w-[85%] whitespace-pre-wrap break-words rounded-2xl rounded-br-sm bg-blue-600 text-white px-3.5 py-2 text-sm">
                {turn.text}
              </p>
            </div>
          ) : (
            <div key={turn.id} className="space-y-2">
              <p className="max-w-[92%] w-fit whitespace-pre-wrap break-words rounded-2xl rounded-bl-sm bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700 text-gray-800 dark:text-gray-200 px-3.5 py-2 text-sm">
                {turn.text}
              </p>
              {turn.drafts?.map((state, index) => (
                <DraftCard
                  key={index}
                  state={state}
                  today={today}
                  activeLedgerId={activeLedger?.id}
                  onSave={() => saveDraft(turn.id, index, state.draft)}
                  onEdit={() => editDraft(turn.id, index, state.draft)}
                  onDiscard={() => updateDraft(turn.id, index, { status: 'discarded', error: undefined })}
                />
              ))}
            </div>
          ),
        )}

        {sending && <p className="text-sm text-gray-500 dark:text-gray-400 px-1">Thinking…</p>}

        {(error || (lastIsUser && !sending)) && (
          <div role="alert" className="flex items-start justify-between gap-3 rounded-lg border border-red-200 dark:border-red-900 bg-red-50 dark:bg-red-900/20 px-3 py-2">
            <p className="text-sm text-red-700 dark:text-red-300">{error || 'No reply came back for your last message.'}</p>
            {lastIsUser && (
              <button
                type="button"
                onClick={() => void request(turns)}
                className="shrink-0 text-sm font-medium text-red-700 dark:text-red-300 hover:underline"
              >
                Retry
              </button>
            )}
          </div>
        )}
        <div ref={endRef} />
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          send(input);
        }}
        className="sticky bottom-0 -mx-4 -mb-4 px-4 pt-3 pb-4 bg-gray-50 dark:bg-gray-900"
      >
        {dictation.listening && (
          <p role="status" className="mb-1.5 text-xs text-gray-500 dark:text-gray-400">
            Listening… speak, then check the text before you send.
          </p>
        )}
        {dictation.error && !dictation.listening && (
          <p role="alert" className="mb-1.5 text-xs text-red-600 dark:text-red-400">{dictation.error}</p>
        )}
        <div className="flex items-end gap-2">
          <textarea
            ref={inputRef}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={(e) => {
              // Enter sends; Shift+Enter makes a new line. Ignore Enter while an IME is composing.
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                send(input);
              }
            }}
            rows={1}
            maxLength={ASSISTANT_MESSAGE_MAX}
            placeholder={dictation.listening ? 'Listening…' : 'Ask, or note a spend…'}
            aria-label="Message the assistant"
            className="flex-1 resize-none max-h-32 px-3 py-2.5 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-white placeholder-gray-400 focus:outline-none focus:ring-2 focus:ring-blue-500"
          />
          {dictation.supported && (
            <button
              type="button"
              onClick={toggleMic}
              disabled={sending}
              aria-pressed={dictation.listening}
              aria-label={dictation.listening ? 'Stop listening' : 'Speak your message'}
              title={dictation.listening ? 'Stop listening' : 'Speak your message'}
              className={`px-3 py-2.5 rounded-lg border text-sm disabled:opacity-50 disabled:cursor-not-allowed ${
                dictation.listening
                  ? 'bg-red-600 border-red-600 text-white animate-pulse'
                  : 'bg-white dark:bg-gray-800 border-gray-300 dark:border-gray-600 hover:bg-gray-50 dark:hover:bg-gray-700'
              }`}
            >
              {dictation.listening ? '■' : '🎤'}
            </button>
          )}
          <button
            type="submit"
            disabled={sending || !input.trim()}
            className="px-4 py-2.5 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-50 disabled:cursor-not-allowed text-white text-sm font-medium"
          >
            Send
          </button>
        </div>
      </form>
    </div>
  );
}

function DraftCard({
  state,
  today,
  activeLedgerId,
  onSave,
  onEdit,
  onDiscard,
}: {
  state: AssistantDraftState;
  today: string;
  activeLedgerId?: number;
  onSave: () => void;
  onEdit: () => void;
  onDiscard: () => void;
}) {
  const { draft, status } = state;
  const otherLedger = activeLedgerId !== undefined && draft.ledger_id !== activeLedgerId;
  const isIncome = draft.nature === 'INCOME' || draft.nature === 'LOAN_DISBURSEMENT';
  const category = [draft.category_name, draft.sub_category_name].filter(Boolean).join(' › ');

  const rows: [string, string][] = [];
  if (draft.nature === 'INCOME' || draft.nature === 'EXPENSE') rows.push(['Category', category || 'Uncategorised']);
  if (draft.nature === 'EMI_PAYMENT') {
    rows.push(['Loan', draft.target_account_name ?? '']);
    rows.push(['Split', `${rupees(draft.principal_amount)} principal + ${rupees(draft.interest_amount)} interest`]);
  }
  if (draft.nature === 'LOAN_DISBURSEMENT') rows.push(['Loan', draft.source_account_name]);
  if (draft.payment_method_name) rows.push(['Paid with', draft.payment_method_name]);
  rows.push(['Date', formatDate(draft.transaction_date, today)]);
  if (draft.notes) rows.push(['Notes', draft.notes]);

  const done = status === 'saved' || status === 'discarded' || status === 'editing';

  return (
    <div
      className={`max-w-sm rounded-lg border bg-white dark:bg-gray-800 p-3 ${
        status === 'saved'
          ? 'border-green-300 dark:border-green-800'
          : 'border-gray-200 dark:border-gray-700'
      } ${status === 'discarded' ? 'opacity-60' : ''}`}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="text-[11px] font-semibold uppercase tracking-wide text-gray-500 dark:text-gray-400">
            {status === 'saved' ? 'Saved' : 'Draft'} · {NATURE_LABEL[draft.nature] ?? draft.nature}
            {otherLedger && ` · ${draft.ledger_name}`}
          </p>
          <p className="font-medium text-gray-800 dark:text-gray-200 break-words">{draft.title}</p>
        </div>
        <p className={`font-semibold whitespace-nowrap ${isIncome ? 'text-green-600 dark:text-green-400' : 'text-gray-800 dark:text-gray-200'}`}>
          {rupees(draft.amount)}
        </p>
      </div>

      <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-sm">
        {rows.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-gray-500 dark:text-gray-400">{label}</dt>
            <dd className="text-gray-800 dark:text-gray-200 break-words">{value}</dd>
          </div>
        ))}
      </dl>

      {otherLedger && !done && (
        <p className="mt-2 text-xs text-amber-700 dark:text-amber-400">
          This will be saved to your {draft.ledger_name} ledger, not the one that is open.
        </p>
      )}
      {state.error && <p className="mt-2 text-sm text-red-600 dark:text-red-400">{state.error}</p>}

      {status === 'saved' && <p className="mt-2 text-sm text-green-700 dark:text-green-400">Added to your transactions.</p>}
      {status === 'discarded' && <p className="mt-2 text-sm text-gray-500 dark:text-gray-400">Discarded. Nothing was saved.</p>}
      {status === 'editing' && (
        <p className="mt-2 text-sm text-gray-500 dark:text-gray-400">Opened in the transaction form. It is saved only if you saved it there.</p>
      )}

      {!done && (
        <div className="mt-3 flex items-center gap-2">
          <button
            type="button"
            onClick={onSave}
            disabled={status === 'saving'}
            className="px-3 py-1.5 rounded-lg bg-green-600 hover:bg-green-700 disabled:opacity-50 text-white text-sm font-medium"
          >
            {status === 'saving' ? 'Saving…' : 'Save'}
          </button>
          {!otherLedger && (
            <button
              type="button"
              onClick={onEdit}
              disabled={status === 'saving'}
              className="px-3 py-1.5 rounded-lg border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-300 hover:bg-gray-50 dark:hover:bg-gray-700 disabled:opacity-50 text-sm font-medium"
            >
              Edit
            </button>
          )}
          <button
            type="button"
            onClick={onDiscard}
            disabled={status === 'saving'}
            className="px-3 py-1.5 rounded-lg text-gray-500 dark:text-gray-400 hover:bg-gray-100 dark:hover:bg-gray-700 disabled:opacity-50 text-sm"
          >
            Discard
          </button>
        </div>
      )}
    </div>
  );
}
