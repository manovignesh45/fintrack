package handlers

import (
	"testing"
	"time"

	"github.com/fintrack/backend/internal/models"
)

func TestNormalizeCommitmentReqReference(t *testing.T) {
	yes := true
	target := 5
	tests := []struct {
		name    string
		req     models.CreateCommitmentReq
		wantErr bool
	}{
		{"reference without due day or source account", models.CreateCommitmentReq{Name: "DTH", Amount: 300, IsReference: &yes}, false},
		{"reference needs an amount", models.CreateCommitmentReq{Name: "DTH", IsReference: &yes}, true},
		{"reference cannot be an EMI", models.CreateCommitmentReq{Name: "Loan", Amount: 300, Nature: models.NatureEMIPayment,
			TargetAccountID: &target, PrincipalAmount: 300, IsReference: &yes}, true},
		{"normal bill still needs a source account", models.CreateCommitmentReq{Name: "Rent", Amount: 300}, true},
		{"normal bill", models.CreateCommitmentReq{Name: "Rent", Amount: 300, SourceAccountID: 1}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := normalizeCommitmentReq(&tt.req); (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestUnpaidCommitmentStatus(t *testing.T) {
	month := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		active, reference bool
		want              string
	}{
		{true, false, commitmentStatusDue},
		{true, true, commitmentStatusReference},
		{false, true, commitmentStatusInactive},
		{false, false, commitmentStatusInactive},
	}
	for _, tt := range tests {
		c := models.Commitment{IsActive: tt.active, IsReference: tt.reference}
		if got := unpaidCommitmentStatus(c, month); got != tt.want {
			t.Errorf("active=%v reference=%v: got %s, want %s", tt.active, tt.reference, got, tt.want)
		}
	}
}

func TestAddToCommitmentTotals(t *testing.T) {
	var resp models.CommitmentsMonthResponse
	for _, item := range []models.CommitmentStatus{
		{Status: commitmentStatusPaid, Payment: &models.CommitmentPayment{Amount: 15000}},
		{Status: commitmentStatusDue, Commitment: models.Commitment{Amount: 5000}},
		{Status: commitmentStatusReference, Commitment: models.Commitment{Amount: 2000}},
		{Status: commitmentStatusInactive, Commitment: models.Commitment{Amount: 999}},
	} {
		addToCommitmentTotals(&resp, item)
	}
	if resp.Total != 22000 || resp.PaidTotal != 15000 || resp.DueTotal != 5000 || resp.OthersTotal != 2000 {
		t.Fatalf("unexpected totals: %+v", resp)
	}
}
