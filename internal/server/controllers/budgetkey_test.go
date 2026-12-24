package controllers

import (
	"strings"
	"testing"
)

func TestBudgetKeyRefusesAnEmailTooLongToBeReal(t *testing.T) {
	if key, ok := budgetKey("  A@B.co "); !ok || key != "a@b.co" {
		t.Errorf("a normal email: %q %v", key, ok)
	}
	if _, ok := budgetKey(strings.Repeat("a", maxEmailLen)); !ok {
		t.Error("an email of the maximum length was refused")
	}
	if _, ok := budgetKey(strings.Repeat("a", maxEmailLen+1)); ok {
		t.Error("an email over the maximum length was kept as a key")
	}
}
