package middleware_test

import (
	"testing"
	"time"

	"ledger/internal/server/middleware"
)

func TestBudgetLocksOutOnlyTheClientThatFailed(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := middleware.NewBudget(3, 6, time.Hour, func() time.Time { return now })

	for i := 0; i < 3; i++ {
		if !b.Take("attacker", "owner@example.test") {
			t.Fatalf("attempt %d refused too early", i+1)
		}
	}
	if b.Take("attacker", "owner@example.test") {
		t.Error("a fourth failure from the same client and account was allowed")
	}
	// The real owner, from another address, is not locked out.
	if !b.Take("owner-phone", "owner@example.test") {
		t.Error("someone knowing the email locked the owner out from another address")
	}
	// Nor is anyone else's account.
	if !b.Take("attacker", "other@example.test") {
		t.Error("one account's failures blocked another account")
	}
	// The window ends the lockout.
	now = now.Add(time.Hour)
	if !b.Take("attacker", "owner@example.test") {
		t.Error("still locked out after the window")
	}
}

func TestBudgetCapsGuessingSpreadOverManyClients(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := middleware.NewBudget(3, 6, time.Hour, func() time.Time { return now })
	allowed := 0
	for i := 0; i < 20; i++ {
		if b.Take(string(rune('a'+i)), "owner@example.test") {
			allowed++
		}
	}
	if allowed != 6 {
		t.Errorf("%d guesses allowed across many clients, want 6", allowed)
	}
	// No cap across accounts: a flood on one never blocks a different account.
	if !b.Take("z", "someone-else@example.test") {
		t.Error("a flood on one account blocked another")
	}
}

// Refused attempts don't count against the account, so one address can't use up
// the account's cap and lock the owner out.
func TestBudgetRefusedAttemptsDoNotUseUpTheAccount(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := middleware.NewBudget(3, 6, time.Hour, func() time.Time { return now })
	for i := 0; i < 20; i++ {
		b.Take("attacker", "owner@example.test")
	}
	if !b.Take("owner-phone", "owner@example.test") {
		t.Error("one address's refused attempts locked the owner out")
	}
}

func TestBudgetRefundGivesBackAGoodLogin(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := middleware.NewBudget(2, 4, time.Hour, func() time.Time { return now })
	for i := 0; i < 10; i++ {
		if !b.Take("c", "a@example.test") {
			t.Fatalf("good login %d refused: refunds did not give the attempt back", i+1)
		}
		b.Refund("c", "a@example.test")
	}
}
