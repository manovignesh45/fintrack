package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/toolrunner"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fintrack/backend/internal/models"
)

// The assistant's tools. Everything here is read-only against the database:
// the one "write" tool, propose_transaction, only validates a draft and hands
// it back to the client, which saves it through POST /api/transactions once the
// user confirms.

// assistantScope is what a single chat request is allowed to touch: the
// ledgers of the authenticated user. Tools take an optional ledger_id and
// every one of them goes through ledger() so a model-supplied id can never
// reach another user's data.
type assistantScope struct {
	db             *pgxpool.Pool
	userID         int
	activeLedgerID int
	today          string // user's local date, YYYY-MM-DD

	// Tool handlers run concurrently when the model calls several in one turn.
	mu     sync.Mutex
	drafts []models.AssistantDraft
}

// toolError is an error whose text is meant for the model (bad input it can
// correct). Any other error is logged and reported generically.
type toolError string

func (e toolError) Error() string { return string(e) }

func toolErrorf(format string, args ...any) error {
	return toolError(fmt.Sprintf(format, args...))
}

func (s *assistantScope) ledger(ctx context.Context, requested *int) (int, error) {
	if requested == nil || *requested == s.activeLedgerID {
		return s.activeLedgerID, nil
	}
	var ok bool
	if err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM ledgers WHERE id = $1 AND user_id = $2)", *requested, s.userID).Scan(&ok); err != nil {
		return 0, err
	}
	if !ok {
		return 0, toolErrorf("ledger_id %d is not one of this user's ledgers", *requested)
	}
	return *requested, nil
}

// --- Reference data ---

type userLedger struct {
	ID   int
	Name string
}

func loadUserLedgers(ctx context.Context, db *pgxpool.Pool, userID int) ([]userLedger, error) {
	rows, err := db.Query(ctx, "SELECT id, name FROM ledgers WHERE user_id = $1 ORDER BY id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []userLedger
	for rows.Next() {
		var l userLedger
		if err := rows.Scan(&l.ID, &l.Name); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// buildLedgerReference renders a ledger's accounts, payment methods and
// category tree with their IDs. The active ledger's copy sits in the cached
// part of the system prompt, so the output must be deterministic and must not
// contain anything that changes between requests (balances, dates).
func buildLedgerReference(ctx context.Context, db *pgxpool.Pool, ledgerID int) (string, error) {
	var b strings.Builder

	var name string
	if err := db.QueryRow(ctx, "SELECT name FROM ledgers WHERE id = $1", ledgerID).Scan(&name); err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "Ledger %q (ledger_id %d)\n", name, ledgerID)

	b.WriteString("Accounts:\n")
	rows, err := db.Query(ctx, "SELECT id, name, type, is_active FROM accounts WHERE ledger_id = $1 ORDER BY type, id", ledgerID)
	if err != nil {
		return "", err
	}
	n := 0
	for rows.Next() {
		var id int
		var accName, accType string
		var active bool
		if err := rows.Scan(&id, &accName, &accType, &active); err != nil {
			rows.Close()
			return "", err
		}
		kind := "ASSET"
		if accType == string(models.AccountTypeLiability) {
			kind = "LIABILITY, a loan"
		}
		if !active {
			kind += ", inactive"
		}
		fmt.Fprintf(&b, "- account_id %d: %s (%s)\n", id, accName, kind)
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if n == 0 {
		b.WriteString("- (none)\n")
	}
	if primary, err := getPrimaryAssetAccountID(ctx, db, ledgerID); err == nil {
		fmt.Fprintf(&b, "Default source account for income and expenses: account_id %d\n", primary)
	}

	b.WriteString("Payment methods:\n")
	rows, err = db.Query(ctx, "SELECT id, name FROM payment_methods WHERE ledger_id = $1 ORDER BY id", ledgerID)
	if err != nil {
		return "", err
	}
	n = 0
	for rows.Next() {
		var id int
		var pmName string
		if err := rows.Scan(&id, &pmName); err != nil {
			rows.Close()
			return "", err
		}
		fmt.Fprintf(&b, "- payment_method_id %d: %s\n", id, pmName)
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if n == 0 {
		b.WriteString("- (none)\n")
	}

	b.WriteString("Categories, each followed by its sub-categories as sub_category_id: name\n")
	rows, err = db.Query(ctx, `
		SELECT c.id, c.name, c.nature::text, sc.id, sc.name
		FROM categories c
		LEFT JOIN sub_categories sc ON sc.category_id = c.id
		WHERE c.ledger_id = $1
		ORDER BY c.nature::text, c.name, c.id, sc.name, sc.id`, ledgerID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	lastCat := -1
	for rows.Next() {
		var catID int
		var catName, nature string
		var subID *int
		var subName *string
		if err := rows.Scan(&catID, &catName, &nature, &subID, &subName); err != nil {
			return "", err
		}
		if catID != lastCat {
			if lastCat != -1 {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "- [%s] %s (category_id %d):", nature, catName, catID)
			lastCat = catID
		}
		if subID != nil && subName != nil {
			fmt.Fprintf(&b, " %d: %s;", *subID, *subName)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if lastCat == -1 {
		b.WriteString("- (none)")
	}
	b.WriteString("\n")
	return b.String(), nil
}

// --- Transaction filters shared by search and aggregate ---

type txFilter struct {
	LedgerID        *int     `json:"ledger_id"`
	DateFrom        string   `json:"date_from"`
	DateTo          string   `json:"date_to"`
	Natures         []string `json:"natures"`
	CategoryID      *int     `json:"category_id"`
	SubCategoryID   *int     `json:"sub_category_id"`
	AccountID       *int     `json:"account_id"`
	PaymentMethodID *int     `json:"payment_method_id"`
	Text            string   `json:"text"`
	MinAmount       *float64 `json:"min_amount"`
	MaxAmount       *float64 `json:"max_amount"`
}

// Every join repeats the ledger constraint. The save endpoint does not verify
// that a transaction's category, account or payment-method IDs belong to its
// ledger, so joining on the ID alone could surface another user's names.
const txFromJoined = ` FROM transactions t
	LEFT JOIN sub_categories sc ON sc.id = t.sub_category_id AND sc.ledger_id = t.ledger_id
	LEFT JOIN categories c ON c.id = sc.category_id AND c.ledger_id = t.ledger_id
	LEFT JOIN accounts sa ON sa.id = t.source_account_id AND sa.ledger_id = t.ledger_id
	LEFT JOIN accounts ta ON ta.id = t.target_account_id AND ta.ledger_id = t.ledger_id
	LEFT JOIN payment_methods pm ON pm.id = t.payment_method_id AND pm.ledger_id = t.ledger_id`

// likeEscaper makes a search term literal inside an ILIKE pattern, so "_" or
// "%" typed in a merchant name does not match everything.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

var validNatures = map[string]bool{
	string(models.NatureIncome):           true,
	string(models.NatureExpense):          true,
	string(models.NatureTransfer):         true,
	string(models.NatureEMIPayment):       true,
	string(models.NatureLoanDisbursement): true,
}

func parseToolDate(field, v string) error {
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return toolErrorf("%s must be a date in YYYY-MM-DD format, got %q", field, v)
	}
	return nil
}

// buildTxWhere turns a filter into a WHERE clause over txFromJoined. Values are
// always bound as parameters; only fixed SQL fragments are concatenated.
func buildTxWhere(ledgerID int, f txFilter) (string, []any, error) {
	conds := []string{"t.ledger_id = $1"}
	args := []any{ledgerID}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}

	if f.DateFrom != "" {
		if err := parseToolDate("date_from", f.DateFrom); err != nil {
			return "", nil, err
		}
		add("t.transaction_date >= ?::date", f.DateFrom)
	}
	if f.DateTo != "" {
		if err := parseToolDate("date_to", f.DateTo); err != nil {
			return "", nil, err
		}
		add("t.transaction_date <= ?::date", f.DateTo)
	}
	if len(f.Natures) > 0 {
		for _, n := range f.Natures {
			if !validNatures[n] {
				return "", nil, toolErrorf("unknown nature %q; use INCOME, EXPENSE, EMI_PAYMENT, LOAN_DISBURSEMENT or TRANSFER", n)
			}
		}
		add("t.nature::text = ANY(?::text[])", f.Natures)
	}
	if f.CategoryID != nil {
		add("sc.category_id = ?", *f.CategoryID)
	}
	if f.SubCategoryID != nil {
		add("t.sub_category_id = ?", *f.SubCategoryID)
	}
	if f.AccountID != nil {
		add("(t.source_account_id = ? OR t.target_account_id = ?)", *f.AccountID)
	}
	if f.PaymentMethodID != nil {
		add("t.payment_method_id = ?", *f.PaymentMethodID)
	}
	if text := strings.TrimSpace(f.Text); text != "" {
		add("(t.title ILIKE '%' || ?::text || '%' OR COALESCE(t.notes, '') ILIKE '%' || ?::text || '%')", likeEscaper.Replace(text))
	}
	if f.MinAmount != nil {
		add("t.amount >= ?::numeric", *f.MinAmount)
	}
	if f.MaxAmount != nil {
		add("t.amount <= ?::numeric", *f.MaxAmount)
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// --- search_transactions ---

type searchInput struct {
	txFilter
	Sort  string `json:"sort"`
	Limit int    `json:"limit"`
}

type txRow struct {
	ID              int     `json:"id"`
	Date            string  `json:"date"`
	Title           string  `json:"title"`
	Amount          float64 `json:"amount"`
	Nature          string  `json:"nature"`
	Category        *string `json:"category,omitempty"`
	SubCategory     *string `json:"sub_category,omitempty"`
	SubCategoryID   *int    `json:"sub_category_id,omitempty"`
	Account         *string `json:"account,omitempty"`
	SourceAccountID int     `json:"source_account_id"`
	TargetAccount   *string `json:"target_account,omitempty"`
	TargetAccountID *int    `json:"target_account_id,omitempty"`
	PaymentMethod   *string `json:"payment_method,omitempty"`
	PaymentMethodID *int    `json:"payment_method_id,omitempty"`
	Principal       float64 `json:"principal_amount,omitempty"`
	Interest        float64 `json:"interest_amount,omitempty"`
	Notes           string  `json:"notes,omitempty"`
}

type searchResult struct {
	LedgerID     int     `json:"ledger_id"`
	MatchCount   int     `json:"match_count"`
	MatchTotal   float64 `json:"match_total_amount"`
	Returned     int     `json:"returned"`
	Truncated    bool    `json:"truncated"`
	Transactions []txRow `json:"transactions"`
}

var searchSorts = map[string]string{
	"":            "t.transaction_date DESC, t.created_at DESC",
	"date_desc":   "t.transaction_date DESC, t.created_at DESC",
	"date_asc":    "t.transaction_date ASC, t.created_at ASC",
	"amount_desc": "t.amount DESC, t.transaction_date DESC",
	"amount_asc":  "t.amount ASC, t.transaction_date DESC",
}

func (s *assistantScope) searchTransactions(ctx context.Context, in searchInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	where, args, err := buildTxWhere(ledgerID, in.txFilter)
	if err != nil {
		return nil, err
	}
	order, ok := searchSorts[in.Sort]
	if !ok {
		return nil, toolErrorf("unknown sort %q; use date_desc, date_asc, amount_desc or amount_asc", in.Sort)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	res := searchResult{LedgerID: ledgerID, Transactions: []txRow{}}
	if err := s.db.QueryRow(ctx, "SELECT COUNT(*), COALESCE(SUM(t.amount), 0)::float8"+txFromJoined+where, args...).
		Scan(&res.MatchCount, &res.MatchTotal); err != nil {
		return nil, err
	}
	res.MatchTotal = round2(res.MatchTotal)

	rows, err := s.db.Query(ctx, `SELECT t.id, t.transaction_date, t.title, t.amount::float8, t.nature::text,
			c.name, sc.name, t.sub_category_id, sa.name, t.source_account_id, ta.name, t.target_account_id,
			pm.name, t.payment_method_id, t.principal_amount::float8, t.interest_amount::float8, COALESCE(t.notes, '')`+
		txFromJoined+where+" ORDER BY "+order+fmt.Sprintf(" LIMIT %d", limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r txRow
		var date time.Time
		if err := rows.Scan(&r.ID, &date, &r.Title, &r.Amount, &r.Nature,
			&r.Category, &r.SubCategory, &r.SubCategoryID, &r.Account, &r.SourceAccountID, &r.TargetAccount, &r.TargetAccountID,
			&r.PaymentMethod, &r.PaymentMethodID, &r.Principal, &r.Interest, &r.Notes); err != nil {
			return nil, err
		}
		r.Date = date.Format("2006-01-02")
		if runes := []rune(r.Notes); len(runes) > 200 {
			r.Notes = string(runes[:200]) + "…"
		}
		res.Transactions = append(res.Transactions, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	res.Returned = len(res.Transactions)
	res.Truncated = res.Returned < res.MatchCount
	return res, nil
}

// --- aggregate_transactions ---

type aggregateInput struct {
	txFilter
	GroupBy string `json:"group_by"`
}

type aggGroup struct {
	Key string `json:"key"`
	// ID is the category, sub-category, account or payment-method ID behind the
	// group, when it has one.
	ID      *int    `json:"id,omitempty"`
	Count   int     `json:"count"`
	Total   float64 `json:"total"`
	Average float64 `json:"average_per_transaction"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
}

type aggregateResult struct {
	LedgerID   int     `json:"ledger_id"`
	Count      int     `json:"count"`
	Total      float64 `json:"total"`
	Average    float64 `json:"average_per_transaction"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
	GroupBy    string  `json:"group_by,omitempty"`
	GroupCount *int    `json:"group_count,omitempty"`
	// AveragePerGroup is Total / GroupCount, e.g. average spend per month when
	// grouping by month. Groups with no matching transactions do not exist.
	AveragePerGroup *float64   `json:"average_per_group,omitempty"`
	Groups          []aggGroup `json:"groups,omitempty"`
	GroupsTruncated bool       `json:"groups_truncated,omitempty"`
}

// aggGroupings maps group_by to its label expression, the ID that identifies
// the group (names are not unique: an INCOME and an EXPENSE category can share
// one, and so can two accounts), and whether the groups are a time series
// (ordered by key) or a ranking (ordered by total).
var aggGroupings = map[string]struct {
	expr       string
	id         string
	timeSeries bool
}{
	"category":       {`COALESCE(c.name, CASE WHEN t.nature = 'EMI_PAYMENT' THEN 'EMI payments' ELSE 'Uncategorised' END)`, "c.id", false},
	"sub_category":   {`COALESCE(c.name || ' › ' || sc.name, CASE WHEN t.nature = 'EMI_PAYMENT' THEN 'EMI payments' ELSE 'Uncategorised' END)`, "sc.id", false},
	"nature":         {`t.nature::text`, "NULL::int", false},
	"payment_method": {`COALESCE(pm.name, 'No payment method')`, "pm.id", false},
	"account":        {`COALESCE(sa.name, 'Unknown account')`, "sa.id", false},
	"loan_account":   {`COALESCE(ta.name, 'No loan account')`, "ta.id", false},
	"title":          {`LOWER(TRIM(t.title))`, "NULL::int", false},
	"month":          {`to_char(t.transaction_date, 'YYYY-MM')`, "NULL::int", true},
	"day":            {`to_char(t.transaction_date, 'YYYY-MM-DD')`, "NULL::int", true},
	"weekday":        {`to_char(t.transaction_date, 'ID Dy')`, "NULL::int", true},
}

const maxAggGroups = 120

func (s *assistantScope) aggregateTransactions(ctx context.Context, in aggregateInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	where, args, err := buildTxWhere(ledgerID, in.txFilter)
	if err != nil {
		return nil, err
	}

	const stats = `COUNT(*), COALESCE(SUM(t.amount), 0)::float8, COALESCE(AVG(t.amount), 0)::float8,
		COALESCE(MIN(t.amount), 0)::float8, COALESCE(MAX(t.amount), 0)::float8`

	res := aggregateResult{LedgerID: ledgerID}
	if err := s.db.QueryRow(ctx, "SELECT "+stats+txFromJoined+where, args...).
		Scan(&res.Count, &res.Total, &res.Average, &res.Min, &res.Max); err != nil {
		return nil, err
	}
	res.Total, res.Average, res.Min, res.Max = round2(res.Total), round2(res.Average), round2(res.Min), round2(res.Max)

	if in.GroupBy == "" || in.GroupBy == "none" {
		return res, nil
	}
	g, ok := aggGroupings[in.GroupBy]
	if !ok {
		return nil, toolErrorf("unknown group_by %q", in.GroupBy)
	}
	order := "3 DESC, 1"
	if g.timeSeries {
		order = "1"
	}
	// Categories of different natures may share a name; say which is which
	// unless the filter already narrows to one nature.
	if (in.GroupBy == "category" || in.GroupBy == "sub_category") && len(in.Natures) != 1 {
		g.expr = "(" + g.expr + " || ' [' || t.nature::text || ']')"
	}

	// group_count comes from its own query so a truncated group list cannot
	// skew average_per_group.
	var groupCount int
	if err := s.db.QueryRow(ctx, "SELECT COUNT(*) FROM (SELECT 1"+txFromJoined+where+" GROUP BY "+g.expr+", "+g.id+") groups", args...).Scan(&groupCount); err != nil {
		return nil, err
	}

	rows, err := s.db.Query(ctx, "SELECT "+g.expr+" AS key, "+g.id+" AS id, "+
		`COALESCE(SUM(t.amount), 0)::float8, COUNT(*), COALESCE(AVG(t.amount), 0)::float8,
		 COALESCE(MIN(t.amount), 0)::float8, COALESCE(MAX(t.amount), 0)::float8`+
		txFromJoined+where+" GROUP BY 1, 2 ORDER BY "+order+fmt.Sprintf(" LIMIT %d", maxAggGroups), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res.Groups = []aggGroup{}
	for rows.Next() {
		var gr aggGroup
		if err := rows.Scan(&gr.Key, &gr.ID, &gr.Total, &gr.Count, &gr.Average, &gr.Min, &gr.Max); err != nil {
			return nil, err
		}
		gr.Total, gr.Average, gr.Min, gr.Max = round2(gr.Total), round2(gr.Average), round2(gr.Min), round2(gr.Max)
		res.Groups = append(res.Groups, gr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	res.GroupBy = in.GroupBy
	res.GroupCount = &groupCount
	res.GroupsTruncated = groupCount > len(res.Groups)
	if groupCount > 0 {
		avg := round2(res.Total / float64(groupCount))
		res.AveragePerGroup = &avg
	}
	return res, nil
}

// --- get_monthly_summary ---

type monthlySummaryInput struct {
	LedgerID  *int   `json:"ledger_id"`
	FromMonth string `json:"from_month"`
	ToMonth   string `json:"to_month"`
}

func (s *assistantScope) monthlySummary(ctx context.Context, in monthlySummaryInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	fromT, err := time.Parse("2006-01", in.FromMonth)
	if err != nil {
		return nil, toolErrorf("from_month must be YYYY-MM, got %q", in.FromMonth)
	}
	to := in.ToMonth
	if to == "" {
		to = in.FromMonth
	}
	toT, err := time.Parse("2006-01", to)
	if err != nil {
		return nil, toolErrorf("to_month must be YYYY-MM, got %q", to)
	}
	if toT.Before(fromT) {
		return nil, toolErrorf("to_month must not be before from_month")
	}
	if months := (toT.Year()-fromT.Year())*12 + int(toT.Month()-fromT.Month()) + 1; months > 60 {
		return nil, toolErrorf("range too large: at most 60 months")
	}

	months, err := loadSummaryRange(ctx, s.db, ledgerID, fromT, toT)
	if err != nil {
		return nil, err
	}

	type monthRow struct {
		Month string `json:"month"`
		// Spending is expense + EMI, the figure the Summary screen calls "expense".
		Income   float64 `json:"income"`
		Expense  float64 `json:"expense"`
		EMI      float64 `json:"emi"`
		Spending float64 `json:"spending_expense_plus_emi"`
		Loan     float64 `json:"loan_disbursed"`
		NetFlow  float64 `json:"net_flow"`
	}
	out := struct {
		LedgerID int        `json:"ledger_id"`
		Months   []monthRow `json:"months"`
		Totals   monthRow   `json:"totals"`
		Averages monthRow   `json:"average_per_month"`
	}{LedgerID: ledgerID, Months: make([]monthRow, 0, len(months))}

	for _, m := range months {
		row := monthRow{
			Month: m.Month, Income: round2(m.TotalIncome), Expense: round2(m.TotalExpense), EMI: round2(m.TotalEMI),
			Spending: round2(m.TotalExpense + m.TotalEMI), Loan: round2(m.TotalLoan), NetFlow: round2(m.NetFlow),
		}
		out.Months = append(out.Months, row)
		out.Totals.Income += row.Income
		out.Totals.Expense += row.Expense
		out.Totals.EMI += row.EMI
		out.Totals.Spending += row.Spending
		out.Totals.Loan += row.Loan
		out.Totals.NetFlow += row.NetFlow
	}
	n := float64(len(months))
	t := &out.Totals
	t.Month = fmt.Sprintf("%s to %s", in.FromMonth, to)
	t.Income, t.Expense, t.EMI, t.Spending, t.Loan, t.NetFlow =
		round2(t.Income), round2(t.Expense), round2(t.EMI), round2(t.Spending), round2(t.Loan), round2(t.NetFlow)
	out.Averages = monthRow{
		Month:  fmt.Sprintf("average over %d month(s), including months with no transactions", len(months)),
		Income: round2(t.Income / n), Expense: round2(t.Expense / n), EMI: round2(t.EMI / n),
		Spending: round2(t.Spending / n), Loan: round2(t.Loan / n), NetFlow: round2(t.NetFlow / n),
	}
	return out, nil
}

// --- get_accounts ---

type ledgerOnlyInput struct {
	LedgerID *int `json:"ledger_id"`
}

func (s *assistantScope) accounts(ctx context.Context, in ledgerOnlyInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT id, name, type::text, initial_balance::float8, current_balance::float8,
			interest_rate::float8, is_active
		FROM accounts WHERE ledger_id = $1 ORDER BY type, id`, ledgerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type accountRow struct {
		ID             int     `json:"account_id"`
		Name           string  `json:"name"`
		Type           string  `json:"type"`
		InitialBalance float64 `json:"initial_balance"`
		CurrentBalance float64 `json:"current_balance"`
		InterestRate   float64 `json:"interest_rate_percent,omitempty"`
		IsActive       bool    `json:"is_active"`
	}
	out := struct {
		LedgerID int          `json:"ledger_id"`
		Accounts []accountRow `json:"accounts"`
	}{LedgerID: ledgerID, Accounts: []accountRow{}}
	for rows.Next() {
		var a accountRow
		if err := rows.Scan(&a.ID, &a.Name, &a.Type, &a.InitialBalance, &a.CurrentBalance, &a.InterestRate, &a.IsActive); err != nil {
			return nil, err
		}
		out.Accounts = append(out.Accounts, a)
	}
	return out, rows.Err()
}

// --- get_ledger_reference ---

func (s *assistantScope) ledgerReference(ctx context.Context, in ledgerOnlyInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	return buildLedgerReference(ctx, s.db, ledgerID)
}

// --- get_commitments ---

type commitmentsInput struct {
	LedgerID *int   `json:"ledger_id"`
	Month    string `json:"month"`
}

func (s *assistantScope) commitments(ctx context.Context, in commitmentsInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}
	monthStr := in.Month
	if monthStr == "" && len(s.today) >= 7 {
		monthStr = s.today[:7]
	}
	month, err := parseCommitmentMonth(monthStr)
	if err != nil {
		return nil, toolErrorf("month must be YYYY-MM, got %q", in.Month)
	}
	resp, err := loadCommitmentsMonth(ctx, s.db, ledgerID, month)
	if err != nil {
		return nil, err
	}

	type item struct {
		Name       string   `json:"name"`
		Amount     float64  `json:"amount"`
		Nature     string   `json:"nature"`
		Status     string   `json:"status"`
		DueDate    string   `json:"due_date,omitempty"`
		PaidAmount *float64 `json:"paid_amount,omitempty"`
		PaidOn     *string  `json:"paid_on,omitempty"`
	}
	out := struct {
		LedgerID  int     `json:"ledger_id"`
		Month     string  `json:"month"`
		Total     float64 `json:"total"`
		PaidTotal float64 `json:"paid_total"`
		DueTotal  float64 `json:"due_total"`
		// Reference-only bills: part of Total, never paid or due.
		ReferenceTotal float64 `json:"reference_total"`
		Items          []item  `json:"items"`
	}{LedgerID: ledgerID, Month: resp.Month, Total: round2(resp.Total), PaidTotal: round2(resp.PaidTotal), DueTotal: round2(resp.DueTotal), ReferenceTotal: round2(resp.OthersTotal), Items: []item{}}
	for _, c := range resp.Items {
		it := item{Name: c.Name, Amount: c.Amount, Nature: string(c.Nature), Status: c.Status, DueDate: c.DueDate}
		if c.Payment != nil {
			it.PaidAmount = &c.Payment.Amount
			it.PaidOn = &c.Payment.PaidOn
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// --- propose_transaction ---

type proposeInput struct {
	LedgerID        *int     `json:"ledger_id"`
	Title           string   `json:"title"`
	Amount          float64  `json:"amount"`
	Nature          string   `json:"nature"`
	TransactionDate string   `json:"transaction_date"`
	SourceAccountID *int     `json:"source_account_id"`
	TargetAccountID *int     `json:"target_account_id"`
	SubCategoryID   *int     `json:"sub_category_id"`
	PaymentMethodID *int     `json:"payment_method_id"`
	Notes           string   `json:"notes"`
	PrincipalAmount *float64 `json:"principal_amount"`
	InterestAmount  *float64 `json:"interest_amount"`
}

func (s *assistantScope) lookupAccount(ctx context.Context, ledgerID, id int) (name, accType string, err error) {
	err = s.db.QueryRow(ctx, "SELECT name, type::text FROM accounts WHERE id = $1 AND ledger_id = $2", id, ledgerID).Scan(&name, &accType)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", toolErrorf("account_id %d does not exist in ledger %d", id, ledgerID)
	}
	return name, accType, err
}

// proposeTransaction validates a draft against the ledger and queues it for the
// client. It writes nothing: the same request is re-validated by
// POST /api/transactions when the user confirms.
func (s *assistantScope) proposeTransaction(ctx context.Context, in proposeInput) (any, error) {
	ledgerID, err := s.ledger(ctx, in.LedgerID)
	if err != nil {
		return nil, err
	}

	nature := models.TxNature(in.Nature)
	switch nature {
	case models.NatureIncome, models.NatureExpense, models.NatureEMIPayment, models.NatureLoanDisbursement:
	default:
		return nil, toolErrorf("nature must be INCOME, EXPENSE, EMI_PAYMENT or LOAN_DISBURSEMENT")
	}

	d := models.AssistantDraft{
		LedgerID:        ledgerID,
		Title:           strings.TrimSpace(in.Title),
		Amount:          round2(in.Amount),
		Nature:          nature,
		Notes:           strings.TrimSpace(in.Notes),
		TransactionDate: in.TransactionDate,
	}
	if err := s.db.QueryRow(ctx, "SELECT name FROM ledgers WHERE id = $1", ledgerID).Scan(&d.LedgerName); err != nil {
		return nil, err
	}
	if d.TransactionDate == "" {
		d.TransactionDate = s.today
	}
	if err := parseToolDate("transaction_date", d.TransactionDate); err != nil {
		return nil, err
	}
	// Limits of the transactions table, checked here so a draft never fails on Save.
	if date, _ := time.Parse("2006-01-02", d.TransactionDate); date.Year() < 1970 || date.Year() > 2100 {
		return nil, toolErrorf("transaction_date %s is outside the years 1970-2100", d.TransactionDate)
	}
	if len([]rune(d.Title)) > 255 {
		return nil, toolErrorf("title is too long: at most 255 characters")
	}
	if d.Amount >= 1e10 {
		return nil, toolErrorf("amount is too large: must be below 10,000,000,000")
	}

	var adjustments []string

	// Source account: the loan for a disbursement, otherwise where the money
	// moves; income and expenses fall back to the ledger's primary account, as
	// the transaction form does.
	switch {
	case in.SourceAccountID != nil:
		d.SourceAccountID = *in.SourceAccountID
	case nature == models.NatureLoanDisbursement:
		return nil, toolErrorf("source_account_id is required for LOAN_DISBURSEMENT: it is the loan (LIABILITY) account that was disbursed")
	default:
		primary, err := getPrimaryAssetAccountID(ctx, s.db, ledgerID)
		if err != nil {
			return nil, toolErrorf("ledger %d has no active asset account to record this against; the user needs to create one first", ledgerID)
		}
		d.SourceAccountID = primary
	}
	srcName, srcType, err := s.lookupAccount(ctx, ledgerID, d.SourceAccountID)
	if err != nil {
		return nil, err
	}
	d.SourceAccountName = srcName
	if nature == models.NatureLoanDisbursement && srcType != string(models.AccountTypeLiability) {
		return nil, toolErrorf("for LOAN_DISBURSEMENT, source_account_id must be a LIABILITY (loan) account; %q is an asset account", srcName)
	}
	if nature != models.NatureLoanDisbursement && srcType != string(models.AccountTypeAsset) {
		return nil, toolErrorf("for %s, source_account_id must be an ASSET account (or omitted); %q is a loan account", nature, srcName)
	}

	if nature == models.NatureEMIPayment {
		if in.TargetAccountID == nil {
			return nil, toolErrorf("target_account_id is required for EMI_PAYMENT: it is the loan (LIABILITY) account being repaid")
		}
		tgtName, tgtType, err := s.lookupAccount(ctx, ledgerID, *in.TargetAccountID)
		if err != nil {
			return nil, err
		}
		if tgtType != string(models.AccountTypeLiability) {
			return nil, toolErrorf("for EMI_PAYMENT, target_account_id must be a LIABILITY (loan) account; %q is an asset account", tgtName)
		}
		d.TargetAccountID, d.TargetAccountName = in.TargetAccountID, &tgtName

		if in.PrincipalAmount == nil && in.InterestAmount == nil {
			return nil, toolErrorf("EMI_PAYMENT needs principal_amount and interest_amount that add up to amount; look at an earlier EMI for this loan or ask the user for the split")
		}
		if in.PrincipalAmount != nil {
			d.PrincipalAmount = round2(*in.PrincipalAmount)
		}
		if in.InterestAmount != nil {
			d.InterestAmount = round2(*in.InterestAmount)
		}
		// Given one half of the split, the other follows from the total.
		if in.InterestAmount == nil {
			d.InterestAmount = round2(d.Amount - d.PrincipalAmount)
		}
		if in.PrincipalAmount == nil {
			d.PrincipalAmount = round2(d.Amount - d.InterestAmount)
		}
	} else if in.TargetAccountID != nil {
		adjustments = append(adjustments, "target_account_id dropped (only EMI payments have one)")
	}

	// Only income and expenses are categorised, and only expenses and EMIs carry
	// a payment method; the transaction form clears the rest the same way.
	if in.SubCategoryID != nil {
		if nature == models.NatureIncome || nature == models.NatureExpense {
			var subName, catName, catNature string
			var catID int
			err := s.db.QueryRow(ctx, `SELECT sc.name, c.id, c.name, c.nature::text
				FROM sub_categories sc JOIN categories c ON c.id = sc.category_id
				WHERE sc.id = $1 AND sc.ledger_id = $2`, *in.SubCategoryID, ledgerID).Scan(&subName, &catID, &catName, &catNature)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, toolErrorf("sub_category_id %d does not exist in ledger %d", *in.SubCategoryID, ledgerID)
			}
			if err != nil {
				return nil, err
			}
			if catNature != string(nature) {
				return nil, toolErrorf("sub-category %q is under the %s category %q, so it cannot be used for a %s transaction", subName, catNature, catName, nature)
			}
			d.SubCategoryID, d.SubCategoryName = in.SubCategoryID, &subName
			d.CategoryID, d.CategoryName = &catID, &catName
		} else {
			adjustments = append(adjustments, "sub_category_id dropped ("+in.Nature+" transactions are not categorised)")
		}
	}
	if in.PaymentMethodID != nil {
		if nature == models.NatureExpense || nature == models.NatureEMIPayment {
			var pmName string
			err := s.db.QueryRow(ctx, "SELECT name FROM payment_methods WHERE id = $1 AND ledger_id = $2", *in.PaymentMethodID, ledgerID).Scan(&pmName)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, toolErrorf("payment_method_id %d does not exist in ledger %d", *in.PaymentMethodID, ledgerID)
			}
			if err != nil {
				return nil, err
			}
			d.PaymentMethodID, d.PaymentMethodName = in.PaymentMethodID, &pmName
		} else {
			adjustments = append(adjustments, "payment_method_id dropped ("+in.Nature+" transactions have no payment method)")
		}
	}

	// Same rules the save endpoint applies, so a draft that reaches the user
	// is one that will save.
	req := models.CreateTransactionReq{
		Title: d.Title, Amount: d.Amount, Nature: d.Nature,
		SourceAccountID: d.SourceAccountID, TargetAccountID: d.TargetAccountID,
		PrincipalAmount: d.PrincipalAmount, InterestAmount: d.InterestAmount,
		TransactionDate: d.TransactionDate,
	}
	if err := validateTransactionReq(&req); err != nil {
		return nil, toolError(err.Error())
	}

	s.mu.Lock()
	s.drafts = append(s.drafts, d)
	s.mu.Unlock()

	return struct {
		Status      string                `json:"status"`
		Draft       models.AssistantDraft `json:"draft"`
		Adjustments []string              `json:"adjustments,omitempty"`
	}{
		Status:      "Draft shown to the user with Save / Edit / Discard buttons. It is NOT saved yet.",
		Draft:       d,
		Adjustments: adjustments,
	}, nil
}

// --- Tool definitions ---

// assistantTool wraps a typed handler as an SDK tool: the result is sent to the
// model as JSON (or as-is when it is already a string), toolErrors go back to
// the model verbatim, and unexpected errors are logged and hidden.
func assistantTool[T any](name, description string, properties map[string]any, required []string, fn func(context.Context, T) (any, error)) anthropic.BetaTool {
	schema := anthropic.BetaToolInputSchemaParam{Properties: properties, Required: required}
	return toolrunner.NewBetaTool(name, description, schema,
		func(ctx context.Context, in T) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			var none anthropic.BetaToolResultBlockParamContentUnion
			out, err := fn(ctx, in)
			if err != nil {
				var te toolError
				if errors.As(err, &te) {
					return none, te
				}
				log.Printf("assistant tool %s failed: %v", name, err)
				return none, errors.New("the tool failed with an internal error; do not retry more than once")
			}
			text, ok := out.(string)
			if !ok {
				b, err := json.Marshal(out)
				if err != nil {
					log.Printf("assistant tool %s: marshal result: %v", name, err)
					return none, errors.New("the tool failed with an internal error")
				}
				text = string(b)
			}
			return anthropic.BetaToolResultBlockParamContentUnion{OfText: &anthropic.BetaTextBlockParam{Text: text}}, nil
		})
}

func prop(typ, description string) map[string]any {
	return map[string]any{"type": typ, "description": description}
}

func ledgerProp() map[string]any {
	return prop("integer", "Ledger to use. Omit for the active ledger.")
}

// filterProps are the transaction filters shared by search and aggregate.
func filterProps() map[string]any {
	return map[string]any{
		"ledger_id": ledgerProp(),
		"date_from": prop("string", "First day to include, YYYY-MM-DD."),
		"date_to":   prop("string", "Last day to include, YYYY-MM-DD."),
		"natures": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string", "enum": []string{"INCOME", "EXPENSE", "EMI_PAYMENT", "LOAN_DISBURSEMENT", "TRANSFER"}},
			"description": "Kinds of transaction to include. Without it, income and outgoings are mixed into one figure, which is rarely what a question means. For \"how much did I spend\" use [\"EXPENSE\", \"EMI_PAYMENT\"], or just [\"EXPENSE\"] when the question is about categories.",
		},
		"category_id":       prop("integer", "Only transactions under this category (any of its sub-categories)."),
		"sub_category_id":   prop("integer", "Only transactions under this sub-category."),
		"account_id":        prop("integer", "Only transactions whose source or loan account is this account."),
		"payment_method_id": prop("integer", "Only transactions paid with this payment method."),
		"text":              prop("string", "Case-insensitive substring to find in the title or notes, e.g. a merchant name."),
		"min_amount":        prop("number", "Only transactions of at least this amount."),
		"max_amount":        prop("number", "Only transactions of at most this amount."),
	}
}

func withProps(base map[string]any, extra map[string]any) map[string]any {
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func (s *assistantScope) tools() []anthropic.BetaTool {
	return []anthropic.BetaTool{
		assistantTool("search_transactions",
			"List individual transactions matching the filters, with category, account and payment method names. "+
				"Use it to show specific entries, find the largest or most recent ones, or see how the user filed a similar item before. "+
				"match_count and match_total_amount cover every match, not only the rows returned. "+
				"For totals, averages or breakdowns use aggregate_transactions instead of adding rows up.",
			withProps(filterProps(), map[string]any{
				"sort":  map[string]any{"type": "string", "enum": []string{"date_desc", "date_asc", "amount_desc", "amount_asc"}, "description": "Row order. Default date_desc (newest first)."},
				"limit": prop("integer", "Maximum rows to return, 1-100. Default 20."),
			}), nil, s.searchTransactions),

		assistantTool("aggregate_transactions",
			"Count, total, average, minimum and maximum of the transactions matching the filters, computed in the database, optionally broken down by group_by. "+
				"This is the source for any figure you quote. With group_by, average_per_group is total divided by the number of groups "+
				"(for example average spend per month with group_by month); a group only exists if it has at least one matching transaction.",
			withProps(filterProps(), map[string]any{
				"group_by": map[string]any{
					"type":        "string",
					"enum":        []string{"none", "category", "sub_category", "nature", "payment_method", "account", "loan_account", "title", "month", "day", "weekday"},
					"description": "Breakdown dimension. category, sub_category, payment_method, account, loan_account, nature and title (merchant/description) are ranked by total; month, day and weekday are in time order. Default none.",
				},
			}), nil, s.aggregateTransactions),

		assistantTool("get_monthly_summary",
			"Income, expense, EMI, loan disbursed and net flow for each month in a range, with totals and per-month averages. "+
				"Months with no transactions are included as zeros. Best for trends, month-to-month comparisons and savings rate.",
			map[string]any{
				"ledger_id":  ledgerProp(),
				"from_month": prop("string", "First month, YYYY-MM."),
				"to_month":   prop("string", "Last month, YYYY-MM. Omit for a single month. At most 60 months."),
			}, []string{"from_month"}, s.monthlySummary),

		assistantTool("get_accounts",
			"Accounts of a ledger with current balances. For a LIABILITY (loan) account current_balance is the amount still owed. "+
				"Asset balances only reflect what has been entered in FinTrack since the opening balance, so treat them as approximate.",
			map[string]any{"ledger_id": ledgerProp()}, nil, s.accounts),

		assistantTool("get_commitments",
			"The user's fixed monthly commitments (EMIs, bills, subscriptions) resolved for one month: which are PAID, which are still DUE and when, and the totals. "+
				"REFERENCE items are bills the user lists only to see their monthly total: they have no due date, are not tracked as paid or due, and count in total and reference_total only.",
			map[string]any{
				"ledger_id": ledgerProp(),
				"month":     prop("string", "Month to resolve, YYYY-MM. Default: the current month."),
			}, nil, s.commitments),

		assistantTool("get_ledger_reference",
			"Accounts, payment methods and the category / sub-category tree of a ledger, with their IDs. "+
				"The active ledger's reference is already in your instructions; call this only for one of the user's other ledgers.",
			map[string]any{"ledger_id": prop("integer", "The ledger to describe.")}, []string{"ledger_id"}, s.ledgerReference),

		assistantTool("propose_transaction",
			"Show the user a transaction draft to confirm. Nothing is saved by this call: the app renders the draft as a card with Save, Edit and Discard buttons, and only Save records it. "+
				"Call it once per transaction. All IDs must come from the reference of the ledger the draft is for. "+
				"If the input is rejected, fix it and call again, or ask the user when the missing detail is theirs to give.",
			map[string]any{
				"ledger_id":         prop("integer", "Ledger the transaction belongs to. Omit for the active ledger."),
				"title":             prop("string", "Short description as the user would write it, e.g. \"Lunch\" or the merchant name."),
				"amount":            prop("number", "Total amount in rupees, positive."),
				"nature":            map[string]any{"type": "string", "enum": []string{"INCOME", "EXPENSE", "EMI_PAYMENT", "LOAN_DISBURSEMENT"}, "description": "EXPENSE for spending, INCOME for money received, EMI_PAYMENT for a loan instalment, LOAN_DISBURSEMENT when a lender pays out loan money."},
				"transaction_date":  prop("string", "YYYY-MM-DD. Omit for today."),
				"sub_category_id":   prop("integer", "Sub-category to file an INCOME or EXPENSE under; its category must have the same nature. Omit if nothing fits."),
				"payment_method_id": prop("integer", "How it was paid, for EXPENSE and EMI_PAYMENT. Omit if not stated and no habit is evident."),
				"source_account_id": prop("integer", "Omit for INCOME, EXPENSE and EMI_PAYMENT to use the ledger's default account. For LOAN_DISBURSEMENT it is required and is the loan account."),
				"target_account_id": prop("integer", "EMI_PAYMENT only, required: the loan account being repaid."),
				"principal_amount":  prop("number", "EMI_PAYMENT only: the part of amount that repays principal. principal_amount + interest_amount must equal amount; give one and the other is derived."),
				"interest_amount":   prop("number", "EMI_PAYMENT only: the part of amount that is interest."),
				"notes":             prop("string", "Extra detail the user mentioned that does not belong in the title."),
			}, []string{"title", "amount", "nature"}, s.proposeTransaction),
	}
}
