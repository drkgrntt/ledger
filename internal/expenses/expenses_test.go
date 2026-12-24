package expenses_test

import (
	"bytes"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	. "ledger/internal/expenses"
	"ledger/internal/orgctx"
	"ledger/internal/testutil"
)

func day(s string) dates.Date {
	d, err := dates.Parse(s)
	if err != nil {
		panic(err)
	}
	return d
}

func setup(t *testing.T) (*sql.DB, uuid.UUID) {
	t.Helper()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	cat, err := CreateCategory(ctx, db, CategoryInput{Name: "Software", ScheduleCLine: "18"})
	if err != nil {
		t.Fatal(err)
	}
	return db, cat
}

func addClient(t *testing.T, db *sql.DB, name string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	org, err := orgctx.From(testutil.ContextOf(t, db))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO clients (org_id, name) VALUES ($2, $1) RETURNING id`, name, org).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func valid(cat uuid.UUID) Input {
	return Input{SpentOn: day("2026-03-05"), Vendor: "Acme", CategoryID: cat, AmountCents: 1000, TaxCents: 80}
}

func wantInvalid(t *testing.T, name string, err error) {
	t.Helper()
	if _, ok := apperr.Message(err); !ok {
		t.Errorf("%s: want a validation error, got %v", name, err)
	}
}

func count(t *testing.T, db *sql.DB, table string) (n int) {
	t.Helper()
	if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestExpenseValidation(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	cases := map[string]func(*Input){
		"no date":          func(in *Input) { in.SpentOn = dates.Date{} },
		"year typo":        func(in *Input) { in.SpentOn = dates.New(206, 1, 1) },
		"no vendor":        func(in *Input) { in.Vendor = "  " },
		"nul in vendor":    func(in *Input) { in.Vendor = "a\x00b" },
		"long note":        func(in *Input) { in.Note = strings.Repeat("x", 2001) },
		"zero":             func(in *Input) { in.AmountCents, in.TaxCents = 0, 0 },
		"huge":             func(in *Input) { in.AmountCents = 1 << 62 },
		"tax over":         func(in *Input) { in.TaxCents = 1001 },
		"tax sign":         func(in *Input) { in.TaxCents = -1 },
		"refund tax sign":  func(in *Input) { in.AmountCents, in.TaxCents = -1000, 1 },
		"refund tax over":  func(in *Input) { in.AmountCents, in.TaxCents = -1000, -1001 },
		"no category":      func(in *Input) { in.CategoryID = uuid.Nil },
		"unknown category": func(in *Input) { in.CategoryID = uuid.New() },
		"unknown client":   func(in *Input) { in.ClientID = uuid.New() },
	}
	for name, change := range cases {
		in := valid(cat)
		change(&in)
		_, err := Create(ctx, db, in)
		wantInvalid(t, name, err)
	}
	if n := count(t, db, "expenses") + count(t, db, "vendors"); n != 0 {
		t.Errorf("rejected input wrote %d rows", n)
	}
	for name, in := range map[string]Input{
		"refund":        {SpentOn: day("2026-01-01"), Vendor: "A", CategoryID: cat, AmountCents: -500, TaxCents: -500},
		"tax all of it": {SpentOn: day("2026-01-01"), Vendor: "A", CategoryID: cat, AmountCents: 500, TaxCents: 500},
	} {
		if _, err := Create(ctx, db, in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExpenseCRUDAndVendors(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	client := addClient(t, db, "Bob")
	in := valid(cat)
	in.ClientID, in.Vendor = client, "  Acme   Co "
	id, err := Create(ctx, db, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Vendor = "acme co"
	if _, err := Create(ctx, db, in); err != nil {
		t.Fatal(err)
	}
	e, err := Get(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.Vendor != "Acme Co" || e.Category != "Software" || e.Client != "Bob" || e.AmountCents != 1000 || e.TaxCents != 80 {
		t.Errorf("got %+v", e)
	}
	if n := count(t, db, "vendors"); n != 1 {
		t.Errorf("vendors: %d", n)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			in := valid(cat)
			in.Vendor = "Racer"
			if _, err := Create(ctx, db, in); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := count(t, db, "vendors"); n != 2 {
		t.Errorf("concurrent creates made %d vendors", n)
	}

	in.ClientID, in.AmountCents, in.TaxCents = uuid.Nil, -20, 0
	if err := Update(ctx, db, id, in); err != nil {
		t.Fatal(err)
	}
	if e, _ = Get(ctx, db, id); e.ClientID != uuid.Nil || e.AmountCents != -20 {
		t.Errorf("update: %+v", e)
	}
	if err := Delete(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"delete": Delete(ctx, db, id),
		"update": Update(ctx, db, id, in),
	} {
		if !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s of a missing expense: %v", name, err)
		}
	}
	if _, err := Get(ctx, db, id); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("get: %v", err)
	}
}

func TestExpenseList(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	other, err := CreateCategory(ctx, db, CategoryInput{Name: "Travel"})
	if err != nil {
		t.Fatal(err)
	}
	client := addClient(t, db, "Bob")
	for i := range PageSize + 5 {
		in := valid(cat)
		in.SpentOn = day("2026-01-01").AddDays(i)
		if _, err := Create(ctx, db, in); err != nil {
			t.Fatal(err)
		}
	}
	in := valid(other)
	in.Vendor, in.ClientID, in.SpentOn, in.AmountCents, in.TaxCents = "Rail", client, day("2026-12-31"), -300, 0
	if _, err := Create(ctx, db, in); err != nil {
		t.Fatal(err)
	}
	in.SpentOn = day("2027-01-01")
	if _, err := Create(ctx, db, in); err != nil {
		t.Fatal(err)
	}

	year := Filter{From: day("2026-01-01"), To: day("2026-12-31")}
	p, err := List(ctx, db, year)
	if err != nil {
		t.Fatal(err)
	}
	wantTotal := int64((PageSize+5)*1000 - 300)
	if p.Count != PageSize+6 || len(p.Items) != PageSize || p.Pages != 2 || p.TotalCents != wantTotal || p.TaxCents != (PageSize+5)*80 {
		t.Errorf("count=%d items=%d pages=%d total=%d tax=%d", p.Count, len(p.Items), p.Pages, p.TotalCents, p.TaxCents)
	}
	if p.Items[0].SpentOn != day("2026-12-31") {
		t.Errorf("newest first: %v", p.Items[0].SpentOn)
	}
	year.Page = 2
	if p, _ = List(ctx, db, year); len(p.Items) != 6 || p.TotalCents != wantTotal {
		t.Errorf("page 2: %d items", len(p.Items))
	}
	year.Page = 0

	e := p.Items[0]
	rail, err := Vendors(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	railID := rail[slices.IndexFunc(rail, func(v Vendor) bool { return v.Name == "Rail" })].ID
	for name, f := range map[string]Filter{
		"category": {From: year.From, To: year.To, CategoryID: other},
		"vendor":   {From: year.From, To: year.To, VendorID: railID},
		"client":   {From: year.From, To: year.To, ClientID: client},
	} {
		p, err := List(ctx, db, f)
		if err != nil || p.Count != 1 || p.TotalCents != -300 {
			t.Errorf("%s: %+v %v (%v)", name, p, err, e.ID)
		}
	}
	_, err = List(ctx, db, Filter{From: year.To, To: year.From})
	wantInvalid(t, "reversed range", err)
	_, err = List(ctx, db, Filter{})
	wantInvalid(t, "no range", err)
}

func TestCategories(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	_, err := CreateCategory(ctx, db, CategoryInput{Name: " "})
	wantInvalid(t, "empty", err)
	_, err = CreateCategory(ctx, db, CategoryInput{Name: "SOFTWARE"})
	wantInvalid(t, "duplicate", err)
	if err := UpdateCategory(ctx, db, cat, CategoryInput{Name: "software", ScheduleCLine: "27a"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := GetCategory(ctx, db, cat); c.Name != "software" || c.ScheduleCLine != "27a" {
		t.Errorf("update: %+v", c)
	}
	if err := UpdateCategory(ctx, db, uuid.New(), CategoryInput{Name: "x"}); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("update missing: %v", err)
	}

	id, err := Create(ctx, db, valid(cat))
	if err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, "used by expense", DeleteCategory(ctx, db, cat))
	if err := Delete(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	rule, err := CreateRule(ctx, db, rule(cat))
	if err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, "used by rule", DeleteCategory(ctx, db, cat))
	if err := DeleteRule(ctx, db, rule); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCategory(ctx, db, cat); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCategory(ctx, db, cat); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
}

var pdf = []byte("%PDF-1.7\nhello")

func TestReceipts(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	id, err := Create(ctx, db, valid(cat))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"jpeg": []byte("\xff\xd8\xff\xe0rest"),
		"png":  []byte("\x89PNG\r\n\x1a\nrest"),
		"webp": []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		"gif":  []byte("GIF89a...."),
		"pdf":  pdf,
	} {
		if _, err := AddReceipt(ctx, db, ReceiptInput{ExpenseID: id, Filename: "a", Data: data}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	atLimit := append(bytes.Clone(pdf), make([]byte, MaxReceiptBytes-len(pdf))...)
	if _, err := AddReceipt(ctx, db, ReceiptInput{ExpenseID: id, Filename: "big.pdf", Data: atLimit}); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	for name, data := range map[string][]byte{
		"empty":            nil,
		"over":             append(atLimit, 0),
		"html named pdf":   []byte("<html><script>alert(1)</script>"),
		"svg":              []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`),
		"text":             []byte("just words"),
		"executable bytes": []byte("\x7fELF\x02\x01\x01"),
	} {
		_, err := AddReceipt(ctx, db, ReceiptInput{ExpenseID: id, Filename: "x.pdf", Data: data})
		wantInvalid(t, name, err)
	}
	if _, err := AddReceipt(ctx, db, ReceiptInput{ExpenseID: uuid.New(), Data: pdf}); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("unknown expense: %v", err)
	}

	list, err := Receipts(ctx, db, id)
	if err != nil || len(list) != 6 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	for _, r := range list {
		if r.Data != nil || r.Size == 0 {
			t.Errorf("listing: size=%d loaded=%d", r.Size, len(r.Data))
		}
	}

	rid, err := AddReceipt(ctx, db, ReceiptInput{ExpenseID: id, Filename: "r.pdf", Data: pdf})
	if err != nil {
		t.Fatal(err)
	}
	got, err := GetReceipt(ctx, db, id, rid)
	if err != nil || !bytes.Equal(got.Data, pdf) || got.ContentType != "application/pdf" {
		t.Errorf("get: %+v %v", got.Filename, err)
	}
	if _, err := GetReceipt(ctx, db, uuid.New(), rid); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("another expense's receipt: %v", err)
	}
	if err := DeleteReceipt(ctx, db, uuid.New(), rid); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("delete via another expense: %v", err)
	}
	if err := DeleteReceipt(ctx, db, id, rid); err != nil {
		t.Fatal(err)
	}
	if err := Delete(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, "receipts"); n != 0 {
		t.Errorf("receipts left after delete: %d", n)
	}
}

func TestSafeFilename(t *testing.T) {
	for _, c := range []struct{ in, typ, want string }{
		{"lunch.PDF", "application/pdf", "lunch.pdf"},
		{"photo.jpeg", "image/jpeg", "photo.jpeg"},
		{"../../etc/passwd", "application/pdf", "passwd.pdf"},
		{`C:\Users\me\scan.png`, "image/png", "scan.png"},
		{"evil\"\r\nSet-Cookie: a.pdf", "application/pdf", "evil___Set-Cookie_ a.pdf"},
		{"run.exe", "application/pdf", "run.pdf"},
		{"résumé.pdf", "application/pdf", "r_sum_.pdf"},
		{"", "image/gif", "receipt.gif"},
		{"...", "image/png", "receipt.png"},
		{"x.html", "text/html", "x.bin"},
		{strings.Repeat("a", 300) + ".pdf", "application/pdf", strings.Repeat("a", 80) + ".pdf"},
	} {
		if got := SafeFilename(c.in, c.typ); got != c.want {
			t.Errorf("SafeFilename(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if ServedType("text/html") != "application/octet-stream" || ServedType("image/png") != "image/png" {
		t.Error("served type")
	}
}
