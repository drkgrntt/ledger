package invoicing

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/settings"
	"ledger/internal/testutil"
)

// encoded is how a string appears in an uncompressed page stream.
func encoded(s string) []byte {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return []byte(strings.NewReplacer("\\", `\\`, "(", `\(`, ")", `\)`, "\r", `\r`).Replace(string(b)))
}

var pageRe = regexp.MustCompile(`/Type /Page\b[^s]`)

func renderPlain(t *testing.T, inv Invoice, client clients.Client, biz settings.Settings) []byte {
	t.Helper()
	b, err := render(inv, client, biz, false)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRenderContent(t *testing.T) {
	inv := Invoice{
		Number: "0000007", Status: StatusSent, SubtotalCents: 123400, TaxCents: 100,
		TotalCents: 123500, PaidCents: 500, Notes: "Merci",
		Lines: []Line{{Description: "Дизайн 🎉\tsite", Quantity: "1.5000", UnitCents: 82267, AmountCents: 123400,
			TaxName: "VAT", TaxRate: "8.2500"}},
	}
	b := renderPlain(t, inv, clients.Client{Name: "Łukasz Żółć", Address: "Αθήνα 1"},
		settings.Settings{Name: "Zoë's Büro", Email: "me@x.test", PaymentInstructions: "Pay by wire"})
	for _, want := range []string{
		"Łukasz Żółć", "Αθήνα 1", "Zoë's Büro", "me@x.test", "Invoice 0000007", "Дизайн ? site",
		"VAT 8.25%", "1.5", "1,234.00", "1,235.00", "1,230.00", "Merci", "Pay by wire",
	} {
		if !bytes.Contains(b, encoded(want)) {
			t.Errorf("missing %q", want)
		}
	}
	if n := len(pageRe.FindAll(b, -1)); n != 1 {
		t.Errorf("%d pages", n)
	}
}

func TestRenderPaginates(t *testing.T) {
	inv := Invoice{Number: "1", Status: StatusDraft}
	for range 150 {
		inv.Lines = append(inv.Lines, Line{Description: "row", Quantity: "1", TaxRate: "0"})
	}
	// One description taller than a page, and one unbroken word wider than the column.
	inv.Lines = append(inv.Lines,
		Line{Description: strings.Repeat("long words ", 900) + "THEEND", Quantity: "1", TaxRate: "0"},
		Line{Description: strings.Repeat("x", 2000), Quantity: "1", TaxRate: "0"})
	b := renderPlain(t, inv, clients.Client{Name: "c"}, settings.Settings{})
	if n := len(pageRe.FindAll(b, -1)); n < 4 {
		t.Errorf("%d pages", n)
	}
	if !bytes.Contains(b, encoded("THEEND")) {
		t.Error("end of long description is missing")
	}
	if n := bytes.Count(b, encoded("Unit price")); n < 4 {
		t.Errorf("header repeated %d times", n)
	}
	if bytes.Contains(b, encoded(strings.Repeat("x", 200))) {
		t.Error("long word was not wrapped")
	}
}

func TestPDF(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	var client uuid.UUID
	if err := db.QueryRow(`INSERT INTO clients (name) VALUES ('Ünï') RETURNING id`).Scan(&client); err != nil {
		t.Fatal(err)
	}
	id, err := Create(ctx, db, time.Now(), Input{ClientID: client})
	if err != nil {
		t.Fatal(err)
	}
	b, name, err := PDF(ctx, db, id)
	if err != nil || name != "invoice-0000001.pdf" || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("%q %d %v", name, len(b), err)
	}
	if _, _, err := PDF(ctx, db, uuid.New()); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	if got := filename("../a\"b\r\n é"); got != "invoice----a-b----.pdf" {
		t.Errorf("filename %q", got)
	}
}
