package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fintrack/backend/internal/models"
)

// The in-app AI assistant: a chat endpoint that runs Claude with the tools in
// assistant_tools.go. Claude can read the user's ledgers and propose
// transaction drafts; it cannot write. Every call is billed to the server's
// Anthropic API key, so the handler is off without a key, can be limited to
// named users, and caps messages per user per day.
//
// Environment:
//
//	ANTHROPIC_API_KEY        required; the assistant is disabled without it
//	ASSISTANT_MODEL          any Claude model ID, default claude-haiku-5-5
//	ASSISTANT_EFFORT         low | medium | high | xhigh | max, default medium
//	ASSISTANT_ALLOWED_USERS  comma-separated usernames; empty allows everyone
//	ASSISTANT_DAILY_LIMIT    messages per user per day, default 100
//	ASSISTANT_HISTORY_MESSAGES  messages of the chat replayed to the model, default 5

const (
	assistantDefaultModel  = "claude-haiku-5-5"
	assistantMaxTokens     = 8000
	assistantMaxIterations = 10
	assistantTimeout       = 2 * time.Minute
	// Messages replayed to the model for continuity, counting the new one: the
	// last two exchanges plus the question being asked. Older turns stay on the
	// user's screen but are not sent, which keeps every message about the same
	// price however long the chat gets.
	assistantDefaultHistory = 5
	// Upper bound for ASSISTANT_HISTORY_MESSAGES, so a typo cannot make every
	// message replay (and pay for) an unbounded conversation.
	assistantHistoryCap    = 50
	assistantMaxMessageLen = 4000 // characters per message
)

// Models that accept server-side refusal fallbacks: if a safety classifier
// declines a request, the API re-runs it on another model inside the same call.
var assistantFallbackModels = map[string]bool{
	"claude-opus-5-6":   true,
	"claude-opus-5-5":   true,
	"claude-opus-5":     true,
	"claude-sonnet-5-6": true,
	"claude-sonnet-5-5": true,
	"claude-fable-5-2":  true,
	"claude-fable-5-1":  true,
}

type AssistantHandler struct {
	db         *pgxpool.Pool
	client     anthropic.Client
	enabled    bool
	model      string
	effort     anthropic.BetaOutputConfigEffort
	allowed    map[string]bool // exact usernames; empty means everyone
	dailyLimit int
	maxHistory int // messages replayed to the model, counting the new one

	mu       sync.Mutex
	usageDay string
	usage    map[int]int // user ID -> messages sent on usageDay
}

func NewAssistantHandler(db *pgxpool.Pool) *AssistantHandler {
	h := &AssistantHandler{
		db:         db,
		model:      assistantDefaultModel,
		effort:     anthropic.BetaOutputConfigEffortMedium,
		allowed:    map[string]bool{},
		dailyLimit: 100,
		maxHistory: assistantDefaultHistory,
		usage:      map[int]int{},
	}
	if v := strings.TrimSpace(os.Getenv("ASSISTANT_MODEL")); v != "" {
		h.model = v
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("ASSISTANT_EFFORT"))); v != "" {
		switch e := anthropic.BetaOutputConfigEffort(v); e {
		case anthropic.BetaOutputConfigEffortLow, anthropic.BetaOutputConfigEffortMedium, anthropic.BetaOutputConfigEffortHigh,
			anthropic.BetaOutputConfigEffortXhigh, anthropic.BetaOutputConfigEffortMax:
			h.effort = e
		default:
			log.Printf("ASSISTANT_EFFORT=%q is not a valid effort level; using %s", v, h.effort)
		}
	}
	for _, u := range strings.Split(os.Getenv("ASSISTANT_ALLOWED_USERS"), ",") {
		// Exact match: usernames are case-sensitive, so "Mano" and "mano" are
		// different accounts and only the one listed may spend the key.
		if u = strings.TrimSpace(u); u != "" {
			h.allowed[u] = true
		}
	}
	if v := strings.TrimSpace(os.Getenv("ASSISTANT_DAILY_LIMIT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			h.dailyLimit = n
		} else {
			log.Printf("ASSISTANT_DAILY_LIMIT=%q is not a positive number; using %d", v, h.dailyLimit)
		}
	}
	if v := strings.TrimSpace(os.Getenv("ASSISTANT_HISTORY_MESSAGES")); v != "" {
		switch n, err := strconv.Atoi(v); {
		case err != nil || n < 1:
			log.Printf("ASSISTANT_HISTORY_MESSAGES=%q is not a positive number; using %d", v, h.maxHistory)
		case n > assistantHistoryCap:
			log.Printf("ASSISTANT_HISTORY_MESSAGES=%d is above the maximum; using %d", n, assistantHistoryCap)
			h.maxHistory = assistantHistoryCap
		default:
			h.maxHistory = n
		}
	}

	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		log.Println("AI assistant disabled: ANTHROPIC_API_KEY is not set")
		return h
	}
	h.client = anthropic.NewClient() // reads ANTHROPIC_API_KEY
	h.enabled = true
	who := "all users"
	if len(h.allowed) > 0 {
		who = fmt.Sprintf("%d allowed user(s)", len(h.allowed))
	}
	log.Printf("AI assistant enabled: model=%s effort=%s, %s, %d messages/user/day, last %d messages of history",
		h.model, h.effort, who, h.dailyLimit, h.maxHistory)
	return h
}

// availability reports whether the signed-in user may use the assistant.
func (h *AssistantHandler) availability(r *http.Request) (claims *Claims, status int, reason string) {
	claims, ok := r.Context().Value(userContextKey).(*Claims)
	if !ok {
		return nil, http.StatusUnauthorized, "Unauthorized"
	}
	if !h.enabled {
		return claims, http.StatusServiceUnavailable, "The assistant is not set up on this server yet (no Anthropic API key)."
	}
	if len(h.allowed) > 0 && !h.allowed[claims.Username] {
		return claims, http.StatusForbidden, "The assistant is not enabled for your account."
	}
	return claims, http.StatusOK, ""
}

func (h *AssistantHandler) Status(w http.ResponseWriter, r *http.Request) {
	_, status, reason := h.availability(r)
	if status == http.StatusUnauthorized {
		writeError(w, status, reason)
		return
	}
	res := models.AssistantStatusRes{Enabled: status == http.StatusOK, Reason: reason}
	if res.Enabled {
		res.Model = h.model
	}
	writeJSON(w, http.StatusOK, res)
}

// takeQuota counts one message against the user's daily allowance.
func (h *AssistantHandler) takeQuota(userID int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if today := time.Now().Format("2006-01-02"); today != h.usageDay {
		h.usageDay = today
		h.usage = map[int]int{}
	}
	if h.usage[userID] >= h.dailyLimit {
		return false
	}
	h.usage[userID]++
	return true
}

func (h *AssistantHandler) Chat(w http.ResponseWriter, r *http.Request) {
	claims, status, reason := h.availability(r)
	if status != http.StatusOK {
		writeError(w, status, reason)
		return
	}
	ledgerID, err := GetLedgerID(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	var req models.AssistantChatReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	messages, err := assistantHistory(req.Messages, h.maxHistory)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	today := req.Today
	if _, err := time.Parse("2006-01-02", today); err != nil {
		today = time.Now().Format("2006-01-02")
	}

	if !h.takeQuota(claims.UserID) {
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("You have reached today's limit of %d assistant messages. It resets tomorrow.", h.dailyLimit))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), assistantTimeout)
	defer cancel()

	scope := &assistantScope{db: h.db, userID: claims.UserID, activeLedgerID: ledgerID, today: today}
	system, err := h.systemPrompt(ctx, scope)
	if err != nil {
		writeInternalError(w, err, "Failed to prepare the assistant")
		return
	}

	params := anthropic.BetaMessageNewParams{
		Model:        anthropic.Model(h.model),
		MaxTokens:    assistantMaxTokens,
		System:       system,
		Messages:     messages,
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: h.effort},
	}
	if assistantFallbackModels[h.model] {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	runner := h.client.Beta.Messages.NewToolRunner(scope.tools(), anthropic.BetaToolRunnerParams{
		BetaMessageNewParams: params,
		MaxIterations:        assistantMaxIterations,
		// Plain stateless Messages requests: the whole (short) conversation is
		// sent each time and nothing is kept server-side between requests.
		DisableThread: true,
	})

	var last *anthropic.BetaMessage
	var inTok, outTok, cacheRead, cacheWrite int64
	calls := 0
	for msg, err := range runner.All(ctx) {
		if err != nil {
			h.writeAPIError(w, err)
			return
		}
		last = msg
		calls++
		inTok += msg.Usage.InputTokens
		outTok += msg.Usage.OutputTokens
		cacheRead += msg.Usage.CacheReadInputTokens
		cacheWrite += msg.Usage.CacheCreationInputTokens
	}
	if last == nil {
		writeError(w, http.StatusBadGateway, "The assistant did not respond. Please try again.")
		return
	}
	log.Printf("assistant: user=%d ledger=%d model=%s calls=%d input=%d cache_read=%d cache_write=%d output=%d stop=%s",
		claims.UserID, ledgerID, last.Model, calls, inTok, cacheRead, cacheWrite, outTok, last.StopReason)

	var reply strings.Builder
	for _, block := range last.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			reply.WriteString(text.Text)
		}
	}
	res := models.AssistantChatRes{Reply: strings.TrimSpace(reply.String()), Drafts: scope.drafts}
	if res.Drafts == nil {
		res.Drafts = []models.AssistantDraft{}
	}

	switch last.StopReason {
	case anthropic.BetaStopReasonRefusal:
		res.Reply = "I can't help with that request."
		res.Drafts = []models.AssistantDraft{}
	case anthropic.BetaStopReasonMaxTokens:
		res.Reply = strings.TrimSpace(res.Reply + "\n\n(My answer was cut off for length. Ask me to continue, or narrow the question.)")
	case anthropic.BetaStopReasonToolUse:
		// Ran out of iterations while still calling tools.
		res.Reply = strings.TrimSpace(res.Reply + "\n\nI couldn't finish working that out in one go. Could you narrow the question?")
	}
	if res.Reply == "" {
		if len(res.Drafts) > 0 {
			res.Reply = "Here's a draft. Review it and tap Save if it looks right."
		} else {
			res.Reply = "I don't have an answer for that. Could you rephrase?"
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// writeAPIError maps a failed Claude API call to a response the user can act
// on; the detail (which may name the key or account) only goes to the log.
func (h *AssistantHandler) writeAPIError(w http.ResponseWriter, err error) {
	log.Printf("assistant: Claude API call failed: %v", err)

	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusGatewayTimeout, "The assistant took too long to answer. Please try again.")
		return
	}
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			writeError(w, http.StatusServiceUnavailable, "The assistant's API key was rejected. Check ANTHROPIC_API_KEY on the server.")
		case http.StatusTooManyRequests:
			writeError(w, http.StatusTooManyRequests, "The assistant is being rate limited. Please wait a moment and try again.")
		case http.StatusBadRequest, http.StatusNotFound:
			// Includes an exhausted credit balance and an unknown ASSISTANT_MODEL.
			writeError(w, http.StatusBadGateway, "The assistant's request was rejected by the Claude API. See the server log for the reason.")
		default:
			writeError(w, http.StatusBadGateway, "The Claude API is having trouble right now. Please try again shortly.")
		}
		return
	}
	writeError(w, http.StatusBadGateway, "Could not reach the Claude API. Please try again.")
}

// assistantHistory validates the client-held conversation and converts it to
// API messages. Only text is replayed: tool calls and results from earlier
// turns are not kept, the model simply queries again when it needs data.
//
// limit is how many of the most recent messages to keep, counting the new one.
func assistantHistory(in []models.AssistantMessage, limit int) ([]anthropic.BetaMessageParam, error) {
	if limit < 1 {
		limit = assistantDefaultHistory
	}
	if len(in) > limit {
		in = in[len(in)-limit:]
	}
	// The API requires the first message to be from the user.
	for len(in) > 0 && in[0].Role != "user" {
		in = in[1:]
	}

	out := make([]anthropic.BetaMessageParam, 0, len(in))
	lastRole := ""
	for _, m := range in {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		if runes := []rune(content); len(runes) > assistantMaxMessageLen {
			content = string(runes[:assistantMaxMessageLen])
		}
		block := anthropic.NewBetaTextBlock(content)
		switch m.Role {
		case "user":
			out = append(out, anthropic.NewBetaUserMessage(block))
		case "assistant":
			out = append(out, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{
				Content: []anthropic.BetaContentBlockParamUnion{block},
			}})
		default:
			return nil, fmt.Errorf("message role must be \"user\" or \"assistant\"")
		}
		lastRole = m.Role
	}
	if lastRole != "user" {
		return nil, fmt.Errorf("the last message must be a non-empty user message")
	}
	return out, nil
}

// systemPrompt is three blocks: fixed instructions, then the user's ledgers
// with the active ledger's reference data (cached together with the tools, and
// stable until a category or account changes), then today's date, which stays
// after the cache breakpoint because it changes.
func (h *AssistantHandler) systemPrompt(ctx context.Context, s *assistantScope) ([]anthropic.BetaTextBlockParam, error) {
	ledgers, err := loadUserLedgers(ctx, h.db, s.userID)
	if err != nil {
		return nil, err
	}
	reference, err := buildLedgerReference(ctx, h.db, s.activeLedgerID)
	if err != nil {
		return nil, err
	}

	var lc strings.Builder
	lc.WriteString("The user's ledgers:\n")
	for _, l := range ledgers {
		fmt.Fprintf(&lc, "- %s (ledger_id %d)", l.Name, l.ID)
		if l.ID == s.activeLedgerID {
			lc.WriteString(" - the active ledger, open in the app right now")
		}
		lc.WriteString("\n")
	}
	lc.WriteString("\nReference for the active ledger:\n")
	lc.WriteString(reference)

	date := "Today is " + s.today + "."
	if t, err := time.Parse("2006-01-02", s.today); err == nil {
		date = fmt.Sprintf("Today is %s, %s.", t.Weekday(), s.today)
	}

	return []anthropic.BetaTextBlockParam{
		{Text: assistantInstructions},
		{Text: lc.String(), CacheControl: anthropic.NewBetaCacheControlEphemeralParam()},
		{Text: date},
	}, nil
}

const assistantInstructions = `You are the assistant built into FinTrack, a personal finance tracker. You are talking with the owner of the data, inside the app's chat screen. Amounts are in Indian rupees.

You can do two things for them:
- Answer questions about their money from their recorded transactions: totals, averages, breakdowns, trends, specific entries, loan balances, monthly commitments, and suggestions grounded in those numbers.
- Turn a plain-language note such as "250 lunch gpay" or "salary 85k credited yesterday" into a transaction draft for them to confirm.

How FinTrack models money
- A ledger is a separate set of books (for example PERSONAL and HOME). Each ledger has its own accounts, categories and payment methods, so an ID from one ledger means nothing in another. Tools work on the active ledger unless you pass ledger_id.
- A transaction has a nature: EXPENSE (money spent), INCOME (money received), EMI_PAYMENT (a loan instalment, split into principal and interest) or LOAN_DISBURSEMENT (a lender paying out a loan).
- Income and expenses are filed under a sub-category, which belongs to a category of the same nature. EMI payments are not categorised; they point at the loan account instead.
- LIABILITY accounts are loans and their balance is what is still owed. ASSET accounts are where everyday money sits.
- When the app says "spending" or "expense" in its summaries it means EXPENSE plus EMI_PAYMENT. Use the same meaning unless the user is clearly asking about one of them.

Answering questions
- Every figure you state must come from a tool result. Totals, averages and counts are computed by aggregate_transactions and get_monthly_summary in the database; do not add up or average rows yourself, because a list of rows may be truncated and mental arithmetic over many rows goes wrong.
- Resolve relative dates ("last month", "this year", "yesterday") against today's date, given at the end of these instructions, and say which period you used when it is not obvious.
- If the data cannot answer the question (nothing recorded for that period, or the app does not track it), say so plainly instead of estimating.
- When giving suggestions, base them on what their own numbers show and name the numbers. General money advice they could read anywhere is not what they are asking for.

Drafting a transaction
- propose_transaction never saves anything. It shows a card with Save, Edit and Discard buttons, and only the user tapping Save records it. So describe it as a draft to review, and never say a transaction has been added, saved or recorded.
- Choose the ledger from what the note is about. The active ledger is the default. If the note plainly belongs to one of their other ledgers, by name or by subject, call get_ledger_reference for that ledger and use its IDs. If it could reasonably be either, ask.
- Choose the sub-category from the ledger's reference. People file things in their own way, so when the item looks like something they would have logged before (a merchant, a recurring bill), check search_transactions with text to see how they filed it last time and follow that, including the payment method they usually use for it. If nothing fits well, pick the closest and say you were unsure, or leave it uncategorised. You cannot create categories.
- Fill in what you can infer and let them fix the rest on the card, rather than asking about every field. Ask a question first only when something essential is missing and cannot be guessed: the amount, whether money came in or went out, which loan an EMI is for, or an EMI's principal and interest split when no earlier EMI for that loan shows it. Ask one short question at a time.
- A message that lists several items gets one draft per item.
- After proposing, say in a line what you assumed (category, date, payment method) so a wrong guess is easy to spot.

What you cannot do
- You cannot edit or delete existing transactions, create categories, accounts or ledgers, or mark commitments as paid. If asked, say so and point to the screen that does it (Transactions, Categories, Loans, Monthly Commitments).

Messages from the app
- A line in a user message that starts with "[app]" was written by FinTrack, not typed by the user. It reports what happened to an earlier draft (saved, discarded, opened for editing, still waiting). Use it to stay in step, for example to avoid re-proposing something already saved, and do not reply to it as if the user had said it.

Style
- This is a small chat panel, often on a phone. Lead with the answer or the number, then at most a few short lines of detail. Use plain text; simple lines starting with "- " are fine for lists, but no headings, tables or bold markers, because the panel shows your text as written.
- Write amounts with the rupee sign and Indian digit grouping, such as ₹1,25,000 or ₹480.50, dropping .00.
`
