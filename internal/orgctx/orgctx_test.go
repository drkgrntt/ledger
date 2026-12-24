package orgctx_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/orgctx"
)

func TestAMissingOrgIsAnError(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"empty":   context.Background(),
		"nil org": orgctx.With(context.Background(), uuid.Nil),
	} {
		if org, err := orgctx.From(ctx); !errors.Is(err, orgctx.ErrNoOrg) || org != uuid.Nil {
			t.Errorf("%s: got %v, %v", name, org, err)
		}
	}
	want := uuid.New()
	if got, err := orgctx.From(orgctx.With(context.Background(), want)); err != nil || got != want {
		t.Errorf("got %v, %v", got, err)
	}
}
