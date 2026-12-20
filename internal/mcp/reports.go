package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/dates"
	"ledger/internal/reports"
)

type pnlInput struct {
	From string `json:"from,omitempty" jsonschema:"first date; default January 1 of this year"`
	To   string `json:"to,omitempty" jsonschema:"last date; default today"`
}

type namedAmount struct {
	Name          string `json:"name"`
	ScheduleCLine string `json:"schedule_c_line,omitempty"`
	Amount        amount `json:"amount"`
}

func (t tools) addReportTools(s *sdk.Server) {
	add(s, "profit_and_loss", "Cash-basis profit and loss: payments received plus other income, less expenses, "+
		"with the mileage deduction shown separately. A summary for tax prep, not tax advice.",
		true, t.profitAndLoss)
}

func (t tools) profitAndLoss(ctx context.Context, in pnlInput) (any, error) {
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	var r reports.Range
	if r.From, err = day("from", in.From, dates.New(today.Time().Year(), 1, 1)); err != nil {
		return nil, err
	}
	if r.To, err = day("to", in.To, today); err != nil {
		return nil, err
	}
	p, err := reports.PnL(ctx, t.DB, r)
	if err != nil {
		return nil, err
	}
	categories := []namedAmount{}
	for _, c := range p.Categories {
		categories = append(categories, namedAmount{c.Name, c.ScheduleCLine, cash(c.AmountCents)})
	}
	out := map[string]any{
		"from":              r.From.String(),
		"to":                r.To.String(),
		"income":            cash(p.IncomeCents),
		"other_income":      cash(p.OtherIncomeCents),
		"expenses":          cash(p.ExpenseCents),
		"by_category":       categories,
		"net":               cash(p.NetCents()),
		"mileage_deduction": cash(p.Mileage.TotalCents),
		"net_after_mileage": cash(p.NetAfterMileageCents()),
	}
	if p.Mileage.HasUnrated {
		out["miles_without_a_rate"] = p.Mileage.UnratedMiles
	}
	return out, nil
}
