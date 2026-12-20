package invoicing

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"codeberg.org/go-pdf/fpdf"
	"github.com/google/uuid"

	"ledger/internal/clients"
	"ledger/internal/money"
	"ledger/internal/settings"
)

// The PDF core fonts only cover Latin-1, so a Unicode font is embedded.
var (
	//go:embed fonts/DejaVuSansCondensed.ttf
	fontRegular []byte
	//go:embed fonts/DejaVuSansCondensed-Bold.ttf
	fontBold []byte
)

// PDF renders an invoice and returns it with a safe download filename.
func PDF(ctx context.Context, db *sql.DB, id uuid.UUID) ([]byte, string, error) {
	inv, err := Get(ctx, db, id)
	if err != nil {
		return nil, "", err
	}
	client, err := clients.Get(ctx, db, inv.ClientID)
	if err != nil {
		return nil, "", err
	}
	biz, err := settings.New(db).Get(ctx)
	if err != nil {
		return nil, "", err
	}
	b, err := render(inv, client, biz, true)
	if err != nil {
		return nil, "", err
	}
	return b, filename(inv.Number), nil
}

// filename keeps only characters that are safe in a header and on disk;
// imported numbers can hold anything.
func filename(number string) string {
	safe := strings.Map(func(r rune) rune {
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
			return r
		}
		return '-'
	}, number)
	return "invoice-" + safe[:min(len(safe), 60)] + ".pdf"
}

// printable replaces what the font writer cannot take: it fails on runes
// outside the Basic Multilingual Plane, such as emoji.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case r >= 0xFFFF:
			return '?'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

const (
	margin  = 15.0
	width   = 180.0 // A4 less margins
	bottom  = 280.0
	lineH   = 5.0
	colDesc = 80.0
	colQty  = 20.0
	colUnit = 28.0
	colTax  = 24.0
	colAmt  = width - colDesc - colQty - colUnit - colTax
)

type document struct{ *fpdf.Fpdf }

// wrap splits text into lines no wider than w.
func (d document) wrap(s string, w float64) []string {
	var out []string
	for _, para := range strings.Split(printable(s), "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		out = append(out, d.SplitText(para, w)...)
	}
	return out
}

// room starts a new page if h millimetres do not fit, and reports if it did.
func (d document) room(h float64) bool {
	if d.GetY()+h <= bottom {
		return false
	}
	d.AddPage()
	return true
}

func (d document) block(w float64, s string) {
	for _, line := range d.wrap(s, w) {
		d.room(lineH)
		d.CellFormat(w, lineH, line, "", 2, "L", false, 0, "")
	}
}

func (d document) row(cells [5]string, border string) {
	for i, w := range []float64{colDesc, colQty, colUnit, colTax, colAmt} {
		align := "R"
		if i == 0 {
			align = "L"
		}
		d.CellFormat(w, lineH+1, cells[i], border, 0, align, false, 0, "")
	}
	d.Ln(lineH + 1)
}

func (d document) header() {
	d.SetFont("dejavu", "B", 9)
	d.row([5]string{"Description", "Qty", "Unit price", "Tax", "Amount"}, "B")
	d.SetFont("dejavu", "", 9)
}

func render(inv Invoice, client clients.Client, biz settings.Settings, compress bool) ([]byte, error) {
	d := document{fpdf.New("P", "mm", "A4", "")}
	d.SetCompression(compress)
	// The font parser may write to its input, and these are shared.
	d.AddUTF8FontFromBytes("dejavu", "", slices.Clone(fontRegular))
	d.AddUTF8FontFromBytes("dejavu", "B", slices.Clone(fontBold))
	d.SetMargins(margin, margin, margin)
	d.SetAutoPageBreak(false, margin)
	d.SetTitle("Invoice "+printable(inv.Number), true)
	d.AliasNbPages("")
	d.SetFooterFunc(func() {
		d.SetY(-12)
		d.SetFont("dejavu", "", 8)
		d.CellFormat(width, lineH, fmt.Sprintf("Invoice %s, page %d of {nb}", printable(inv.Number), d.PageNo()),
			"", 0, "R", false, 0, "")
		d.SetFont("dejavu", "", 9)
	})
	d.AddPage()

	d.SetFont("dejavu", "B", 16)
	d.block(width, biz.Name)
	d.SetFont("dejavu", "", 9)
	d.block(width, joinLines(biz.Address, biz.Email))
	d.Ln(lineH)

	d.SetFont("dejavu", "B", 13)
	title := "Invoice " + inv.Number
	switch inv.Status {
	case StatusDraft:
		title += " (DRAFT)"
	case StatusVoid:
		title += " (VOID)"
	}
	d.block(width, title)
	d.SetFont("dejavu", "", 9)
	d.block(width, "Issued: "+inv.IssuedOn.String()+"\nDue: "+inv.DueOn.String())
	d.Ln(lineH)
	d.SetFont("dejavu", "B", 9)
	d.block(width, "Bill to")
	d.SetFont("dejavu", "", 9)
	d.block(width, joinLines(client.Name, client.Contact, client.Address, client.Email))
	d.Ln(lineH)

	d.room(3 * (lineH + 1))
	d.header()
	for _, l := range inv.Lines {
		tax := ""
		if l.TaxName != "" || TrimDecimal(l.TaxRate) != "0" {
			tax = strings.TrimSpace(printable(l.TaxName) + " " + TrimDecimal(l.TaxRate) + "%")
		}
		taxLines := d.wrap(tax, colTax)
		desc := d.wrap(l.Description, colDesc)
		for i := range max(len(desc), len(taxLines)) {
			if d.room(lineH + 1) {
				d.header()
			}
			var cells [5]string
			if i == 0 {
				cells = [5]string{"", TrimDecimal(l.Quantity), money.Format(l.UnitCents), "", money.Format(l.AmountCents)}
			}
			if i < len(desc) {
				cells[0] = desc[i]
			}
			if i < len(taxLines) {
				cells[3] = taxLines[i]
			}
			d.row(cells, "")
		}
	}

	d.room(5*(lineH+1) + 2)
	d.Line(margin, d.GetY()+1, margin+width, d.GetY()+1)
	d.Ln(2)
	total := func(label string, cents int64, style string) {
		d.SetFont("dejavu", style, 9)
		d.CellFormat(width-colAmt, lineH+1, label, "", 0, "R", false, 0, "")
		d.CellFormat(colAmt, lineH+1, money.Format(cents), "", 1, "R", false, 0, "")
	}
	total("Subtotal", inv.SubtotalCents, "")
	total("Tax", inv.TaxCents, "")
	total("Total", inv.TotalCents, "B")
	total("Paid", inv.PaidCents, "")
	total("Balance due (USD)", inv.BalanceCents(), "B")

	for _, section := range [][2]string{{"Notes", inv.Notes}, {"Payment instructions", biz.PaymentInstructions}} {
		if section[1] == "" {
			continue
		}
		d.Ln(lineH)
		d.room(2 * lineH)
		d.SetFont("dejavu", "B", 9)
		d.block(width, section[0])
		d.SetFont("dejavu", "", 9)
		d.block(width, section[1])
	}

	var buf bytes.Buffer
	if err := d.Output(&buf); err != nil {
		return nil, fmt.Errorf("render pdf: %w", err)
	}
	return buf.Bytes(), nil
}

func joinLines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n")
}

// TrimDecimal is how quantities and tax rates are shown: "1.5000" is "1.5".
func TrimDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}
