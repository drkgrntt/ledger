package clients_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/testutil"
)

func invalid(t *testing.T, what string, err error) {
	t.Helper()
	if _, ok := apperr.Message(err); !ok {
		t.Errorf("%s: want a validation error, got %v", what, err)
	}
}

func notFound(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("%s: want not found, got %v", what, err)
	}
}

func TestClientWrites(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)

	for what, in := range map[string]clients.Input{
		"no name":    {Name: "  "},
		"long name":  {Name: strings.Repeat("x", 201)},
		"nul":        {Name: "a\x00b"},
		"negative":   {Name: "A", DefaultRateCents: -1},
		"huge rate":  {Name: "A", DefaultRateCents: clients.MaxRateCents + 1},
		"bad email":  {Name: "A", Email: "nope"},
		"two emails": {Name: "A", Email: "a@b.co, c@d.co"},
	} {
		_, err := clients.Create(ctx, db, in)
		invalid(t, what, err)
	}

	c, err := clients.Create(ctx, db, clients.Input{Name: " Acme ", Email: "a@b.co", DefaultRateCents: 12550})
	if err != nil || c.Name != "Acme" || c.DefaultRateCents != 12550 {
		t.Fatalf("create: %+v %v", c, err)
	}
	if err := clients.Update(ctx, db, c.ID, clients.Input{Name: "Acme 2", DefaultRateCents: 100}); err != nil {
		t.Fatal(err)
	}
	invalid(t, "update", clients.Update(ctx, db, c.ID, clients.Input{}))
	if got, _ := clients.Get(ctx, db, c.ID); got.Name != "Acme 2" || got.DefaultRateCents != 100 || got.Email != "" {
		t.Errorf("updated: %+v", got)
	}

	if err := clients.Archive(ctx, db, c.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := clients.List(ctx, db, false); len(list) != 0 {
		t.Errorf("archived still listed: %v", list)
	}
	if got, err := clients.Get(ctx, db, c.ID); err != nil || got.ArchivedAt == nil {
		t.Errorf("history: %+v %v", got, err)
	}
	if err := clients.Unarchive(ctx, db, c.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := clients.List(ctx, db, false); len(list) != 1 {
		t.Errorf("unarchive: %v", list)
	}

	notFound(t, "update", clients.Update(ctx, db, uuid.New(), clients.Input{Name: "x"}))
	notFound(t, "archive", clients.Archive(ctx, db, uuid.New()))
	notFound(t, "unarchive", clients.Unarchive(ctx, db, uuid.New()))
}

func TestProjects(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	c, err := clients.Create(ctx, db, clients.Input{Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	negative := int64(-1)
	_, err = clients.CreateProject(ctx, db, clients.ProjectInput{ClientID: c.ID})
	invalid(t, "no name", err)
	_, err = clients.CreateProject(ctx, db, clients.ProjectInput{ClientID: c.ID, Name: "p", RateCents: &negative})
	invalid(t, "negative", err)
	_, err = clients.CreateProject(ctx, db, clients.ProjectInput{ClientID: uuid.New(), Name: "p"})
	notFound(t, "unknown client", err)

	id, err := clients.CreateProject(ctx, db, clients.ProjectInput{ClientID: c.ID, Name: "Site"})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := clients.GetProject(ctx, db, id); p.RateCents != nil || p.ClientName != "Acme" {
		t.Errorf("empty rate: %+v", p)
	}
	rate := int64(0) // zero is a rate, not "use the client's"
	if err := clients.UpdateProject(ctx, db, id, clients.ProjectInput{Name: "Site 2", RateCents: &rate}); err != nil {
		t.Fatal(err)
	}
	if p, _ := clients.GetProject(ctx, db, id); p.Name != "Site 2" || p.RateCents == nil || *p.RateCents != 0 {
		t.Errorf("updated: %+v", p)
	}

	picker := func(keep uuid.UUID) int {
		list, err := clients.PickerProjects(ctx, db, keep)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if err := clients.Archive(ctx, db, c.ID); err != nil {
		t.Fatal(err)
	}
	if picker(uuid.Nil) != 0 || picker(id) != 1 {
		t.Error("archived client's projects in picker")
	}
	_, err = clients.CreateProject(ctx, db, clients.ProjectInput{ClientID: c.ID, Name: "late"})
	invalid(t, "archived client", err)
	if err := clients.Unarchive(ctx, db, c.ID); err != nil {
		t.Fatal(err)
	}

	if err := clients.ArchiveProject(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if active, _ := clients.ListProjects(ctx, db, c.ID, false); len(active) != 0 || picker(uuid.Nil) != 0 {
		t.Error("archived project still offered")
	}
	if all, _ := clients.ListProjects(ctx, db, c.ID, true); len(all) != 1 {
		t.Error("archived project lost")
	}

	_, err = clients.GetProject(ctx, db, uuid.New())
	notFound(t, "get", err)
	notFound(t, "update", clients.UpdateProject(ctx, db, uuid.New(), clients.ProjectInput{Name: "x"}))
	notFound(t, "archive", clients.ArchiveProject(ctx, db, uuid.New()))
}
