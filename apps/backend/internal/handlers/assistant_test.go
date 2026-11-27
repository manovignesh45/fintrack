package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fintrack/backend/internal/models"
)

func TestBuildTxWhere(t *testing.T) {
	acc := 7
	min := 100.0
	where, args, err := buildTxWhere(3, txFilter{
		DateFrom: "2026-10-01", DateTo: "2026-10-31",
		Natures: []string{"EXPENSE", "EMI_PAYMENT"}, AccountID: &acc, Text: " zomato ", MinAmount: &min,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := " WHERE t.ledger_id = $1 AND t.transaction_date >= $2::date AND t.transaction_date <= $3::date" +
		" AND t.nature::text = ANY($4::text[]) AND (t.source_account_id = $5 OR t.target_account_id = $5)" +
		" AND (t.title ILIKE '%' || $6::text || '%' OR COALESCE(t.notes, '') ILIKE '%' || $6::text || '%')" +
		" AND t.amount >= $7::numeric"
	if where != want {
		t.Errorf("where =\n%s\nwant\n%s", where, want)
	}
	if len(args) != 7 || args[0] != 3 || args[5] != "zomato" {
		t.Errorf("args = %v", args)
	}

	// Wildcards in a search term are matched literally.
	if _, args, _ := buildTxWhere(1, txFilter{Text: `50%_off\`}); args[1] != `50\%\_off\\` {
		t.Errorf("escaped text = %q", args[1])
	}

	for _, bad := range []txFilter{{DateFrom: "last month"}, {DateTo: "2026-13-01"}, {Natures: []string{"SPENDING"}}} {
		_, _, err := buildTxWhere(1, bad)
		var te toolError
		if !errors.As(err, &te) {
			t.Errorf("filter %+v: want a toolError, got %v", bad, err)
		}
	}
}

func TestAssistantHistory(t *testing.T) {
	msgs, err := assistantHistory([]models.AssistantMessage{
		{Role: "assistant", Content: "leading assistant turn is dropped"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "  "},
		{Role: "assistant", Content: "hello"},
		{Role: "user", Content: "spent 250 on lunch"},
	}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].OfUser == nil || msgs[1].OfAssistant == nil || msgs[2].OfUser == nil {
		t.Fatalf("unexpected history shape: %d messages", len(msgs))
	}

	for name, in := range map[string][]models.AssistantMessage{
		"empty":             nil,
		"ends on reply":     {{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}},
		"blank user turn":   {{Role: "user", Content: "   "}},
		"unknown role":      {{Role: "user", Content: "hi"}, {Role: "system", Content: "x"}, {Role: "user", Content: "y"}},
		"only an assistant": {{Role: "assistant", Content: "hello"}},
	} {
		if _, err := assistantHistory(in, 5); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	long := strings.Repeat("x", assistantMaxMessageLen+50)
	// An odd count of alternating turns, so the conversation ends on the user.
	many := make([]models.AssistantMessage, 0, 21)
	for i := 0; i < 21; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		many = append(many, models.AssistantMessage{Role: role, Content: long})
	}
	// The limit is whatever the server is configured with; 0 means the default.
	for limit, want := range map[int]int{5: 5, 9: 9, 1: 1, 0: assistantDefaultHistory, 100: 21} {
		msgs, err = assistantHistory(many, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != want || msgs[0].OfUser == nil || msgs[len(msgs)-1].OfUser == nil {
			t.Errorf("limit %d: want the last %d messages, starting and ending with the user; got %d", limit, want, len(msgs))
		}
	}
	// A window that would open on an assistant turn drops it rather than
	// sending a conversation the API rejects.
	msgs, err = assistantHistory(many[:10], 5)
	if err == nil {
		t.Error("a conversation ending on the assistant should be rejected")
	}
	msgs, err = assistantHistory(append(many[:4:4], models.AssistantMessage{Role: "user", Content: "second in a row"}, models.AssistantMessage{Role: "user", Content: "new question"}), 5)
	if err != nil || len(msgs) != 4 || msgs[0].OfUser == nil {
		t.Errorf("window opening on an assistant turn: %d messages, err %v", len(msgs), err)
	}
	if got := len(msgs[0].OfUser.Content[0].OfText.Text); got != assistantMaxMessageLen {
		t.Errorf("message length = %d, want %d", got, assistantMaxMessageLen)
	}
}

// --- Database-backed tests ---

type assistantFixture struct {
	pool                        *pgxpool.Pool
	userID, ledgerID            int
	otherUserID, otherLedgerID  int
	bankID, loanID              int
	foodID, diningID, groceryID int
	salarySubID, gpayID         int
	secondLedgerID, secondSubID int
}

// newAssistantFixture seeds two throwaway users in the development database
// (skipping when it is not reachable) and removes them when the test ends.
func newAssistantFixture(t *testing.T) *assistantFixture {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		url = "postgres://fintrack:fintrack_secret@localhost:5433/fintrack?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err == nil {
		err = pool.Ping(ctx)
	}
	if err != nil {
		t.Skipf("database not reachable, skipping: %v", err)
	}

	f := &assistantFixture{pool: pool}
	bg := context.Background()
	one := func(dest *int, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(bg, sql, args...).Scan(dest); err != nil {
			t.Fatalf("seed %q: %v", sql, err)
		}
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	one(&f.userID, "INSERT INTO users (username, password_hash) VALUES ($1, 'x') RETURNING id", "assistant_test_"+suffix)
	one(&f.otherUserID, "INSERT INTO users (username, password_hash) VALUES ($1, 'x') RETURNING id", "assistant_other_"+suffix)
	t.Cleanup(func() {
		pool.Exec(bg, "DELETE FROM users WHERE id = ANY($1)", []int{f.userID, f.otherUserID})
		pool.Close()
	})

	one(&f.ledgerID, "INSERT INTO ledgers (user_id, name) VALUES ($1, 'PERSONAL') RETURNING id", f.userID)
	one(&f.secondLedgerID, "INSERT INTO ledgers (user_id, name) VALUES ($1, 'HOME') RETURNING id", f.userID)
	one(&f.otherLedgerID, "INSERT INTO ledgers (user_id, name) VALUES ($1, 'PERSONAL') RETURNING id", f.otherUserID)

	one(&f.bankID, "INSERT INTO accounts (ledger_id, name, type) VALUES ($1, 'Test Bank', 'ASSET') RETURNING id", f.ledgerID)
	one(&f.loanID, "INSERT INTO accounts (ledger_id, name, type, current_balance) VALUES ($1, 'Car Loan', 'LIABILITY', 500000) RETURNING id", f.ledgerID)
	one(&f.foodID, "INSERT INTO categories (ledger_id, name, nature) VALUES ($1, 'Food', 'EXPENSE') RETURNING id", f.ledgerID)
	one(&f.diningID, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Dining out') RETURNING id", f.ledgerID, f.foodID)
	one(&f.groceryID, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Groceries') RETURNING id", f.ledgerID, f.foodID)
	var salaryCat, homeCat, homeBank int
	one(&salaryCat, "INSERT INTO categories (ledger_id, name, nature) VALUES ($1, 'Salary', 'INCOME') RETURNING id", f.ledgerID)
	one(&f.salarySubID, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Monthly pay') RETURNING id", f.ledgerID, salaryCat)
	one(&f.gpayID, "INSERT INTO payment_methods (ledger_id, name) VALUES ($1, 'GPay') RETURNING id", f.ledgerID)

	one(&homeBank, "INSERT INTO accounts (ledger_id, name, type) VALUES ($1, 'Home Bank', 'ASSET') RETURNING id", f.secondLedgerID)
	one(&homeCat, "INSERT INTO categories (ledger_id, name, nature) VALUES ($1, 'Repairs', 'EXPENSE') RETURNING id", f.secondLedgerID)
	one(&f.secondSubID, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Plumbing') RETURNING id", f.secondLedgerID, homeCat)

	tx := func(title string, amount float64, nature, date string, sub, pm, target *int, principal, interest float64) {
		t.Helper()
		if _, err := pool.Exec(bg, `INSERT INTO transactions
			(ledger_id, title, amount, nature, source_account_id, target_account_id, sub_category_id, payment_method_id, principal_amount, interest_amount, transaction_date)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			f.ledgerID, title, amount, nature, f.bankID, target, sub, pm, principal, interest, date); err != nil {
			t.Fatalf("seed transaction %s: %v", title, err)
		}
	}
	tx("Zomato", 450, "EXPENSE", "2026-10-03", &f.diningID, &f.gpayID, nil, 0, 0)
	tx("Zomato", 350.50, "EXPENSE", "2026-10-18", &f.diningID, &f.gpayID, nil, 0, 0)
	tx("BigBasket", 2200, "EXPENSE", "2026-10-20", &f.groceryID, nil, nil, 0, 0)
	tx("Zomato", 500, "EXPENSE", "2026-11-05", &f.diningID, &f.gpayID, nil, 0, 0)
	tx("Salary", 85000, "INCOME", "2026-10-01", &f.salarySubID, nil, nil, 0, 0)
	tx("Car EMI", 12000, "EMI_PAYMENT", "2026-10-05", nil, nil, &f.loanID, 9000, 3000)
	// A transaction in the other user's ledger that must never show up.
	var otherBank int
	one(&otherBank, "INSERT INTO accounts (ledger_id, name, type) VALUES ($1, 'Other Bank', 'ASSET') RETURNING id", f.otherLedgerID)
	if _, err := pool.Exec(bg, `INSERT INTO transactions (ledger_id, title, amount, nature, source_account_id, transaction_date)
		VALUES ($1, 'Zomato', 99999, 'EXPENSE', $2, '2026-10-10')`, f.otherLedgerID, otherBank); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *assistantFixture) scope() *assistantScope {
	return &assistantScope{db: f.pool, userID: f.userID, activeLedgerID: f.ledgerID, today: "2026-11-27"}
}

func TestAssistantReadTools(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := context.Background()
	s := f.scope()

	// Totals by category for October: expenses only.
	out, err := s.aggregateTransactions(ctx, aggregateInput{
		txFilter: txFilter{DateFrom: "2026-10-01", DateTo: "2026-10-31", Natures: []string{"EXPENSE"}},
		GroupBy:  "sub_category",
	})
	if err != nil {
		t.Fatal(err)
	}
	agg := out.(aggregateResult)
	if agg.Count != 3 || agg.Total != 3000.50 || agg.Max != 2200 || agg.Min != 350.50 {
		t.Errorf("october expenses = %+v", agg)
	}
	if len(agg.Groups) != 2 || agg.Groups[0].Key != "Food › Groceries" || agg.Groups[0].Total != 2200 ||
		agg.Groups[1].Key != "Food › Dining out" || agg.Groups[1].Total != 800.50 || agg.Groups[1].Count != 2 {
		t.Errorf("groups = %+v", agg.Groups)
	}
	if agg.AveragePerGroup == nil || *agg.AveragePerGroup != 1500.25 {
		t.Errorf("average_per_group = %v", agg.AveragePerGroup)
	}

	// Spending (expense + EMI) per month, in time order, EMI labelled.
	out, err = s.aggregateTransactions(ctx, aggregateInput{
		txFilter: txFilter{Natures: []string{"EXPENSE", "EMI_PAYMENT"}}, GroupBy: "month",
	})
	if err != nil {
		t.Fatal(err)
	}
	agg = out.(aggregateResult)
	if len(agg.Groups) != 2 || agg.Groups[0].Key != "2026-10" || agg.Groups[0].Total != 15000.50 || agg.Groups[1].Key != "2026-11" || agg.Groups[1].Total != 500 {
		t.Errorf("monthly spending = %+v", agg.Groups)
	}

	// Search by merchant: only this user's rows, newest first, names resolved.
	out, err = s.searchTransactions(ctx, searchInput{txFilter: txFilter{Text: "zomato"}, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	sr := out.(searchResult)
	if sr.MatchCount != 3 || sr.MatchTotal != 1300.50 || sr.Returned != 2 || !sr.Truncated {
		t.Errorf("search = %+v", sr)
	}
	first := sr.Transactions[0]
	if first.Date != "2026-11-05" || first.SubCategory == nil || *first.SubCategory != "Dining out" ||
		first.PaymentMethod == nil || *first.PaymentMethod != "GPay" || first.SubCategoryID == nil || *first.SubCategoryID != f.diningID {
		t.Errorf("first row = %+v", first)
	}

	// Monthly summary, zero-filled, with averages.
	out, err = s.monthlySummary(ctx, monthlySummaryInput{FromMonth: "2026-09", ToMonth: "2026-11"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	var ms struct {
		Months []struct {
			Month    string  `json:"month"`
			Income   float64 `json:"income"`
			Spending float64 `json:"spending_expense_plus_emi"`
			NetFlow  float64 `json:"net_flow"`
		} `json:"months"`
		Averages struct {
			Spending float64 `json:"spending_expense_plus_emi"`
		} `json:"average_per_month"`
	}
	if err := json.Unmarshal(b, &ms); err != nil {
		t.Fatal(err)
	}
	if len(ms.Months) != 3 || ms.Months[0].Spending != 0 || ms.Months[1].Income != 85000 ||
		ms.Months[1].Spending != 15000.50 || ms.Months[1].NetFlow != 69999.50 || ms.Averages.Spending != 5166.83 {
		t.Errorf("monthly summary = %s", b)
	}

	// Accounts and reference.
	out, err = s.accounts(ctx, ledgerOnlyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(out); !strings.Contains(string(b), `"name":"Car Loan","type":"LIABILITY","initial_balance":0,"current_balance":500000`) {
		t.Errorf("accounts = %s", b)
	}
	ref, err := buildLedgerReference(ctx, f.pool, f.ledgerID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf(`Ledger "PERSONAL" (ledger_id %d)`, f.ledgerID),
		fmt.Sprintf("- account_id %d: Car Loan (LIABILITY, a loan)", f.loanID),
		fmt.Sprintf("Default source account for income and expenses: account_id %d", f.bankID),
		fmt.Sprintf("- payment_method_id %d: GPay", f.gpayID),
		fmt.Sprintf("- [EXPENSE] Food (category_id %d): %d: Dining out; %d: Groceries;", f.foodID, f.diningID, f.groceryID),
		fmt.Sprintf("%d: Monthly pay;", f.salarySubID),
	} {
		if !strings.Contains(ref, want) {
			t.Errorf("reference is missing %q:\n%s", want, ref)
		}
	}
	if again, _ := buildLedgerReference(ctx, f.pool, f.ledgerID); again != ref {
		t.Error("reference is not deterministic, which would defeat prompt caching")
	}

	// Same-named categories of different natures stay separate groups.
	var otherIncome, otherIncomeSub, otherExpense, otherExpenseSub, strangerAccount int
	bg := context.Background()
	scan := func(dest *int, sql string, args ...any) {
		t.Helper()
		if err := f.pool.QueryRow(bg, sql, args...).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	scan(&otherIncome, "INSERT INTO categories (ledger_id, name, nature) VALUES ($1, 'Other', 'INCOME') RETURNING id", f.ledgerID)
	scan(&otherIncomeSub, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Misc') RETURNING id", f.ledgerID, otherIncome)
	scan(&otherExpense, "INSERT INTO categories (ledger_id, name, nature) VALUES ($1, 'Other', 'EXPENSE') RETURNING id", f.ledgerID)
	scan(&otherExpenseSub, "INSERT INTO sub_categories (ledger_id, category_id, name) VALUES ($1, $2, 'Misc') RETURNING id", f.ledgerID, otherExpense)
	scan(&strangerAccount, "SELECT id FROM accounts WHERE ledger_id = $1", f.otherLedgerID)
	for _, row := range []struct {
		title  string
		amount float64
		nature string
		sub    *int
		target *int
	}{
		{"Gift received", 700, "INCOME", &otherIncomeSub, nil},
		{"Misc 100%_off", 40, "EXPENSE", &otherExpenseSub, nil},
		// A row pointing at another user's account, which the save endpoint does not prevent.
		{"Stray transfer", 5, "TRANSFER", nil, &strangerAccount},
	} {
		if _, err := f.pool.Exec(bg, `INSERT INTO transactions (ledger_id, title, amount, nature, source_account_id, sub_category_id, target_account_id, transaction_date)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'2026-11-20')`, f.ledgerID, row.title, row.amount, row.nature, f.bankID, row.sub, row.target); err != nil {
			t.Fatal(err)
		}
	}
	out, err = s.aggregateTransactions(ctx, aggregateInput{txFilter: txFilter{DateFrom: "2026-11-20", DateTo: "2026-11-20", Natures: []string{"INCOME", "EXPENSE"}}, GroupBy: "category"})
	if err != nil {
		t.Fatal(err)
	}
	agg = out.(aggregateResult)
	if len(agg.Groups) != 2 || *agg.GroupCount != 2 || agg.Groups[0].Key != "Other [INCOME]" || agg.Groups[0].Total != 700 ||
		*agg.Groups[0].ID != otherIncome || agg.Groups[1].Key != "Other [EXPENSE]" || agg.Groups[1].Total != 40 {
		t.Errorf("same-named categories = %+v", agg.Groups)
	}

	// Another user's account name never comes back, even when a row points at it.
	out, err = s.aggregateTransactions(ctx, aggregateInput{txFilter: txFilter{Natures: []string{"TRANSFER"}}, GroupBy: "loan_account"})
	if err != nil {
		t.Fatal(err)
	}
	if agg = out.(aggregateResult); len(agg.Groups) != 1 || agg.Groups[0].Key != "No loan account" {
		t.Errorf("stray transfer groups = %+v", agg.Groups)
	}
	out, err = s.searchTransactions(ctx, searchInput{txFilter: txFilter{Text: "stray"}})
	if err != nil {
		t.Fatal(err)
	}
	if sr = out.(searchResult); sr.MatchCount != 1 || sr.Transactions[0].TargetAccount != nil {
		t.Errorf("stray transfer row leaks a name: %+v", sr.Transactions)
	}

	// "_" and "%" in a search term are literal, not wildcards.
	out, _ = s.searchTransactions(ctx, searchInput{txFilter: txFilter{Text: "_"}})
	if sr = out.(searchResult); sr.MatchCount != 1 || sr.Transactions[0].Title != "Misc 100%_off" {
		t.Errorf(`search for "_" matched %d rows`, sr.MatchCount)
	}

	// Ledger isolation: the user's own second ledger is fine, another user's is not.
	if _, err := s.accounts(ctx, ledgerOnlyInput{LedgerID: &f.secondLedgerID}); err != nil {
		t.Errorf("own second ledger rejected: %v", err)
	}
	for name, call := range map[string]func() (any, error){
		"search": func() (any, error) {
			return s.searchTransactions(ctx, searchInput{txFilter: txFilter{LedgerID: &f.otherLedgerID}})
		},
		"aggregate": func() (any, error) {
			return s.aggregateTransactions(ctx, aggregateInput{txFilter: txFilter{LedgerID: &f.otherLedgerID}})
		},
		"accounts":  func() (any, error) { return s.accounts(ctx, ledgerOnlyInput{LedgerID: &f.otherLedgerID}) },
		"reference": func() (any, error) { return s.ledgerReference(ctx, ledgerOnlyInput{LedgerID: &f.otherLedgerID}) },
		"propose": func() (any, error) {
			return s.proposeTransaction(ctx, proposeInput{LedgerID: &f.otherLedgerID, Title: "x", Amount: 1, Nature: "EXPENSE"})
		},
	} {
		_, err := call()
		var te toolError
		if !errors.As(err, &te) || !strings.Contains(err.Error(), "not one of this user's ledgers") {
			t.Errorf("%s on another user's ledger: want a ledger error, got %v", name, err)
		}
	}
}

func TestAssistantProposeTransaction(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := context.Background()
	s := f.scope()

	var before int
	f.pool.QueryRow(ctx, "SELECT COUNT(*) FROM transactions WHERE ledger_id = $1", f.ledgerID).Scan(&before)

	// A plain expense: account and date default, names resolved.
	if _, err := s.proposeTransaction(ctx, proposeInput{
		Title: " Lunch ", Amount: 250, Nature: "EXPENSE", SubCategoryID: &f.diningID, PaymentMethodID: &f.gpayID,
	}); err != nil {
		t.Fatal(err)
	}
	d := s.drafts[0]
	if d.Title != "Lunch" || d.LedgerName != "PERSONAL" || d.SourceAccountID != f.bankID || d.SourceAccountName != "Test Bank" ||
		d.TransactionDate != "2026-11-27" || *d.CategoryName != "Food" || *d.SubCategoryName != "Dining out" || *d.PaymentMethodName != "GPay" {
		t.Errorf("draft = %+v", d)
	}

	// Income drops a payment method instead of failing.
	if _, err := s.proposeTransaction(ctx, proposeInput{
		Title: "Salary", Amount: 85000, Nature: "INCOME", SubCategoryID: &f.salarySubID, PaymentMethodID: &f.gpayID, TransactionDate: "2026-11-26",
	}); err != nil {
		t.Fatal(err)
	}
	if d := s.drafts[1]; d.PaymentMethodID != nil || d.TransactionDate != "2026-11-26" {
		t.Errorf("income draft = %+v", d)
	}

	// EMI: interest is derived from the principal, target must be the loan.
	principal := 9100.10
	if _, err := s.proposeTransaction(ctx, proposeInput{
		Title: "Car EMI", Amount: 12000, Nature: "EMI_PAYMENT", TargetAccountID: &f.loanID, PrincipalAmount: &principal,
	}); err != nil {
		t.Fatal(err)
	}
	if d := s.drafts[2]; d.InterestAmount != 2899.90 || *d.TargetAccountName != "Car Loan" {
		t.Errorf("emi draft = %+v", d)
	}

	// A draft in the user's other ledger uses that ledger's accounts.
	if _, err := s.proposeTransaction(ctx, proposeInput{
		LedgerID: &f.secondLedgerID, Title: "Plumber", Amount: 800, Nature: "EXPENSE", SubCategoryID: &f.secondSubID,
	}); err != nil {
		t.Fatal(err)
	}
	if d := s.drafts[3]; d.LedgerID != f.secondLedgerID || d.LedgerName != "HOME" || d.SourceAccountName != "Home Bank" {
		t.Errorf("second-ledger draft = %+v", d)
	}

	// Everything below is rejected with a message the model can act on.
	zero := 0.0
	for name, tc := range map[string]struct {
		in   proposeInput
		want string
	}{
		"income sub-category on an expense": {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", SubCategoryID: &f.salarySubID}, "cannot be used for a EXPENSE"},
		"sub-category from another ledger":  {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", SubCategoryID: &f.secondSubID}, "does not exist in ledger"},
		"zero amount":                       {proposeInput{Title: "x", Amount: 0, Nature: "EXPENSE"}, "amount must be positive"},
		"missing title":                     {proposeInput{Title: "  ", Amount: 10, Nature: "EXPENSE"}, "title is required"},
		"transfer is not offered":           {proposeInput{Title: "x", Amount: 10, Nature: "TRANSFER"}, "nature must be"},
		"bad date":                          {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", TransactionDate: "yesterday"}, "YYYY-MM-DD"},
		"emi without a loan":                {proposeInput{Title: "x", Amount: 10, Nature: "EMI_PAYMENT", PrincipalAmount: &zero}, "target_account_id is required"},
		"emi against an asset account":      {proposeInput{Title: "x", Amount: 10, Nature: "EMI_PAYMENT", TargetAccountID: &f.bankID, PrincipalAmount: &zero}, "must be a LIABILITY"},
		"emi without a split":               {proposeInput{Title: "x", Amount: 10, Nature: "EMI_PAYMENT", TargetAccountID: &f.loanID}, "principal_amount and interest_amount"},
		"emi split over the total":          {proposeInput{Title: "x", Amount: 10, Nature: "EMI_PAYMENT", TargetAccountID: &f.loanID, PrincipalAmount: &principal}, "cannot be negative"},
		"loan disbursement without a loan":  {proposeInput{Title: "x", Amount: 10, Nature: "LOAN_DISBURSEMENT"}, "source_account_id is required"},
		"loan disbursement into an asset":   {proposeInput{Title: "x", Amount: 10, Nature: "LOAN_DISBURSEMENT", SourceAccountID: &f.bankID}, "must be a LIABILITY"},
		"expense paid from a loan account":  {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", SourceAccountID: &f.loanID}, "must be an ASSET account"},
		"amount beyond the column":          {proposeInput{Title: "x", Amount: 1e10, Nature: "EXPENSE"}, "amount is too large"},
		"title beyond the column":           {proposeInput{Title: strings.Repeat("x", 256), Amount: 10, Nature: "EXPENSE"}, "title is too long"},
		"year zero":                         {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", TransactionDate: "0000-01-01"}, "outside the years"},
		"unknown account":                   {proposeInput{Title: "x", Amount: 10, Nature: "EXPENSE", SourceAccountID: &f.otherLedgerID}, "does not exist in ledger"},
	} {
		_, err := s.proposeTransaction(ctx, tc.in)
		var te toolError
		if !errors.As(err, &te) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want a toolError containing %q, got %v", name, tc.want, err)
		}
	}
	if len(s.drafts) != 4 {
		t.Errorf("rejected proposals must not be queued: %d drafts", len(s.drafts))
	}

	// Proposing must not write anything.
	var after int
	f.pool.QueryRow(ctx, "SELECT COUNT(*) FROM transactions WHERE ledger_id = $1", f.ledgerID).Scan(&after)
	if after != before {
		t.Errorf("propose_transaction wrote to the database: %d -> %d transactions", before, after)
	}
}

// fakeClaude is a stand-in for the Messages API that plays back scripted
// responses and records what it was sent.
type fakeClaude struct {
	mu        sync.Mutex
	requests  []map[string]any
	headers   []http.Header
	responses []string // one content array per call
}

func (fc *fakeClaude) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("fake Claude got invalid JSON: %v", err)
		}
		fc.mu.Lock()
		i := len(fc.requests)
		fc.requests = append(fc.requests, req)
		fc.headers = append(fc.headers, r.Header.Clone())
		fc.mu.Unlock()
		if r.URL.Path != "/v1/messages" || i >= len(fc.responses) {
			t.Errorf("unexpected call %d to %s", i, r.URL.Path)
			http.Error(w, `{"type":"error","error":{"type":"invalid_request_error","message":"unexpected"}}`, http.StatusBadRequest)
			return
		}
		stop := "end_turn"
		if strings.Contains(fc.responses[i], `"tool_use"`) {
			stop = "tool_use"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"msg_%d","type":"message","role":"assistant","model":"claude-opus-5-5","content":%s,
			"stop_reason":%q,"stop_sequence":null,"usage":{"input_tokens":1200,"output_tokens":80,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`,
			i, fc.responses[i], stop)
	}
}

func chatRequest(f *assistantFixture, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/assistant/chat", bytes.NewBufferString(body))
	ctx := context.WithValue(r.Context(), userContextKey, &Claims{UserID: f.userID, Username: "Tester"})
	ctx = context.WithValue(ctx, ledgerContextKey, f.ledgerID)
	return r.WithContext(ctx)
}

func TestAssistantChatEndToEnd(t *testing.T) {
	f := newAssistantFixture(t)

	fc := &fakeClaude{responses: []string{
		// Turn 1: two tools at once - look up the habit and total October food.
		fmt.Sprintf(`[{"type":"tool_use","id":"toolu_1","name":"search_transactions","input":{"text":"zomato","limit":1}},
		  {"type":"tool_use","id":"toolu_2","name":"aggregate_transactions","input":{"date_from":"2026-10-01","date_to":"2026-10-31","natures":["EXPENSE"],"category_id":%d}}]`, f.foodID),
		// Turn 2: a bad proposal (income sub-category) the model must be told about.
		fmt.Sprintf(`[{"type":"tool_use","id":"toolu_3","name":"propose_transaction","input":{"title":"Zomato","amount":320,"nature":"EXPENSE","sub_category_id":%d}}]`, f.salarySubID),
		// Turn 3: corrected proposal.
		fmt.Sprintf(`[{"type":"tool_use","id":"toolu_4","name":"propose_transaction","input":{"title":"Zomato","amount":320,"nature":"EXPENSE","sub_category_id":%d,"payment_method_id":%d,"transaction_date":"2026-11-26"}}]`, f.diningID, f.gpayID),
		// Turn 4: the answer.
		`[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":"Draft ready: Zomato ₹320 under Food › Dining out, paid by GPay, dated yesterday. You spent ₹3,000.50 on food in October."}]`,
	}}
	srv := httptest.NewServer(fc.handler(t))
	defer srv.Close()

	h := &AssistantHandler{
		db:         f.pool,
		client:     anthropic.NewClient(option.WithAPIKey("test-key"), option.WithBaseURL(srv.URL), option.WithMaxRetries(0)),
		enabled:    true,
		model:      assistantDefaultModel,
		effort:     anthropic.BetaOutputConfigEffortMedium,
		allowed:    map[string]bool{},
		dailyLimit: 2,
		maxHistory: assistantDefaultHistory,
		usage:      map[int]int{},
	}

	w := httptest.NewRecorder()
	h.Chat(w, chatRequest(f, `{"today":"2026-11-27","messages":[{"role":"user","content":"zomato 320 yesterday, and how much did I spend on food in october?"}]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var res models.AssistantChatRes
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Reply, "Draft ready: Zomato ₹320") {
		t.Errorf("reply = %q", res.Reply)
	}
	if len(res.Drafts) != 1 {
		t.Fatalf("want exactly the corrected draft, got %d: %+v", len(res.Drafts), res.Drafts)
	}
	d := res.Drafts[0]
	if d.Amount != 320 || d.TransactionDate != "2026-11-26" || *d.SubCategoryID != f.diningID || *d.CategoryName != "Food" ||
		*d.PaymentMethodName != "GPay" || d.SourceAccountID != f.bankID || d.LedgerID != f.ledgerID {
		t.Errorf("draft = %+v", d)
	}

	if len(fc.requests) != 4 {
		t.Fatalf("want 4 API calls, got %d", len(fc.requests))
	}
	first := fc.requests[0]
	// The default model, Haiku, does not accept server-side fallbacks.
	if first["model"] != "claude-haiku-5-5" || first["fallbacks"] != nil {
		t.Errorf("model/fallbacks = %v / %v", first["model"], first["fallbacks"])
	}
	if oc, _ := first["output_config"].(map[string]any); oc["effort"] != "medium" {
		t.Errorf("output_config = %v", first["output_config"])
	}
	if _, has := first["thread"]; has {
		t.Error("requests should be plain stateless messages, not a message thread")
	}
	if beta := strings.Join(fc.headers[0].Values("Anthropic-Beta"), ","); strings.Contains(beta, "server-side-fallback") {
		t.Errorf("anthropic-beta = %q", beta)
	}
	if tools, _ := first["tools"].([]any); len(tools) != 7 {
		t.Errorf("want 7 tools, got %d", len(tools))
	}
	system, _ := first["system"].([]any)
	if len(system) != 3 {
		t.Fatalf("want 3 system blocks, got %d", len(system))
	}
	ledgerBlock := system[1].(map[string]any)
	if ledgerBlock["cache_control"] == nil || !strings.Contains(ledgerBlock["text"].(string), "the active ledger") ||
		!strings.Contains(ledgerBlock["text"].(string), "Dining out") || !strings.Contains(ledgerBlock["text"].(string), "HOME") {
		t.Errorf("ledger block = %v", ledgerBlock)
	}
	if got := system[2].(map[string]any)["text"]; got != "Today is Friday, 2026-11-27." {
		t.Errorf("date block = %v", got)
	}

	// The system prompt and tools must be byte-identical across the loop, or
	// replayed thinking blocks and the prompt cache are invalidated.
	firstSys, _ := json.Marshal(first["system"])
	firstTools, _ := json.Marshal(first["tools"])
	for i, req := range fc.requests[1:] {
		sys, _ := json.Marshal(req["system"])
		tools, _ := json.Marshal(req["tools"])
		if !bytes.Equal(sys, firstSys) || !bytes.Equal(tools, firstTools) {
			t.Errorf("request %d changed the system prompt or tools", i+2)
		}
	}

	// Turn 2 carries both tool results in a single user message, with real data.
	msgs := fc.requests[1]["messages"].([]any)
	results := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	if len(results) != 2 {
		t.Fatalf("want 2 tool results in one message, got %d", len(results))
	}
	all, _ := json.Marshal(results)
	if !strings.Contains(string(all), `\"match_count\":3`) || !strings.Contains(string(all), `\"total\":3000.5`) {
		t.Errorf("tool results = %s", all)
	}
	// Turn 3 carries the rejection as an error result.
	msgs = fc.requests[2]["messages"].([]any)
	rejection := msgs[len(msgs)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if rejection["is_error"] != true || !strings.Contains(fmt.Sprint(rejection["content"]), "cannot be used for a EXPENSE") {
		t.Errorf("rejection result = %v", rejection)
	}

	// Daily limit: the second message is allowed, the third is not.
	fc.responses = append(fc.responses, `[{"type":"text","text":"ok"}]`)
	w = httptest.NewRecorder()
	h.Chat(w, chatRequest(f, `{"messages":[{"role":"user","content":"hi"}]}`))
	if w.Code != http.StatusOK {
		t.Errorf("second message: status %d: %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.Chat(w, chatRequest(f, `{"messages":[{"role":"user","content":"hi again"}]}`))
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("third message: want 429, got %d: %s", w.Code, w.Body)
	}
	if len(fc.requests) != 5 {
		t.Errorf("a rate-limited message must not reach the API: %d calls", len(fc.requests))
	}

	// A configured model is the one called, with fallbacks where supported.
	h.model, h.dailyLimit = "claude-opus-5-6", 3
	fc.responses = append(fc.responses, `[{"type":"text","text":"ok"}]`)
	w = httptest.NewRecorder()
	h.Chat(w, chatRequest(f, `{"messages":[{"role":"user","content":"hi"}]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("configured model: status %d: %s", w.Code, w.Body)
	}
	if req := fc.requests[5]; req["model"] != "claude-opus-5-6" || req["fallbacks"] != "default" {
		t.Errorf("model/fallbacks = %v / %v", req["model"], req["fallbacks"])
	}
	if beta := strings.Join(fc.headers[5].Values("Anthropic-Beta"), ","); !strings.Contains(beta, "server-side-fallback-2026-07-01") {
		t.Errorf("anthropic-beta = %q", beta)
	}
}

func TestAssistantCommitmentsReferenceOnly(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `INSERT INTO commitments (ledger_id, name, amount, nature, due_day, source_account_id, is_reference)
		VALUES ($1, 'Rent', 10000, 'EXPENSE', 5, $2, FALSE), ($1, 'DTH', 300, 'EXPENSE', 1, NULL, TRUE)`, f.ledgerID, f.bankID); err != nil {
		t.Fatal(err)
	}
	out, err := f.scope().commitments(ctx, commitmentsInput{Month: "2026-11"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	for _, want := range []string{
		`"total":10300,"paid_total":0,"due_total":10000,"reference_total":300`,
		`{"name":"DTH","amount":300,"nature":"EXPENSE","status":"REFERENCE"}`,
		`"status":"DUE","due_date":"2026-11-05"`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("commitments = %s, want it to contain %s", b, want)
		}
	}
}

func TestAssistantAvailability(t *testing.T) {
	as := func(username string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/assistant/status", nil)
		return r.WithContext(context.WithValue(r.Context(), userContextKey, &Claims{UserID: 1, Username: username}))
	}
	status := func(h *AssistantHandler, username string) models.AssistantStatusRes {
		w := httptest.NewRecorder()
		h.Status(w, as(username))
		var res models.AssistantStatusRes
		json.Unmarshal(w.Body.Bytes(), &res)
		return res
	}

	off := &AssistantHandler{model: "claude-opus-5-5", allowed: map[string]bool{}}
	if res := status(off, "mano"); res.Enabled || res.Reason == "" || res.Model != "" {
		t.Errorf("no API key: %+v", res)
	}
	w := httptest.NewRecorder()
	off.Chat(w, as("mano"))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("chat without an API key: want 503, got %d", w.Code)
	}

	limited := &AssistantHandler{enabled: true, model: "claude-haiku-5-5", allowed: map[string]bool{"mano": true}}
	if res := status(limited, "mano"); !res.Enabled || res.Model != "claude-haiku-5-5" {
		t.Errorf("allowed user: %+v", res)
	}
	// Usernames are case-sensitive, so "Mano" is a different account that
	// anyone could register; it must not inherit mano's access.
	for _, other := range []string{"Mano", "MANO", "someone"} {
		if res := status(limited, other); res.Enabled {
			t.Errorf("%q is off the allow-list but got: %+v", other, res)
		}
	}
	w = httptest.NewRecorder()
	limited.Chat(w, as("someone"))
	if w.Code != http.StatusForbidden {
		t.Errorf("chat off the allow-list: want 403, got %d", w.Code)
	}
}

func TestValidateEMISplit(t *testing.T) {
	loan := 2
	req := func(amount, principal, interest float64) *models.CreateTransactionReq {
		return &models.CreateTransactionReq{
			Title: "EMI", Amount: amount, Nature: models.NatureEMIPayment, SourceAccountID: 1, TargetAccountID: &loan,
			PrincipalAmount: principal, InterestAmount: interest, TransactionDate: "2026-11-27",
		}
	}
	// Valid to the paisa, though the float sum is not exactly the total.
	if err := validateTransactionReq(req(12345.67, 10000.10, 2345.57)); err != nil {
		t.Errorf("valid split rejected: %v", err)
	}
	for name, r := range map[string]*models.CreateTransactionReq{
		"one paisa short":                req(100.01, 50, 50),
		"sub-paisa parts that round off": req(100.01, 50.004, 50.004),
		"over the total":                 req(100, 60, 50),
	} {
		if err := validateTransactionReq(r); err == nil {
			t.Errorf("%s: expected the split to be rejected", name)
		}
	}
}

func TestAssistantConfigFromEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "") // keep the handler disabled: no client is built
	for value, want := range map[string]int{
		"":     assistantDefaultHistory,
		"8":    8,
		" 12 ": 12,
		"1":    1,
		"0":    assistantDefaultHistory,
		"-3":   assistantDefaultHistory,
		"lots": assistantDefaultHistory,
		"500":  assistantHistoryCap,
	} {
		t.Setenv("ASSISTANT_HISTORY_MESSAGES", value)
		if got := NewAssistantHandler(nil).maxHistory; got != want {
			t.Errorf("ASSISTANT_HISTORY_MESSAGES=%q: maxHistory = %d, want %d", value, got, want)
		}
	}
	for value, want := range map[string]string{
		"":                    "claude-haiku-5-5",
		"  ":                  "claude-haiku-5-5",
		" claude-sonnet-5-6 ": "claude-sonnet-5-6",
	} {
		t.Setenv("ASSISTANT_MODEL", value)
		if got := NewAssistantHandler(nil).model; got != want {
			t.Errorf("ASSISTANT_MODEL=%q: model = %q, want %q", value, got, want)
		}
	}
}
