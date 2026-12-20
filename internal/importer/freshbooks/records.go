package freshbooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ledger/internal/money"
)

// flex reads a JSON string, number or bool as text, and null as "". FreshBooks
// sends ids and quantities as either numbers or strings depending on the path.
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case string(b) == "null":
		*f = ""
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flex(strings.TrimSpace(s))
	case len(b) > 0 && (b[0] == '{' || b[0] == '['):
		return fmt.Errorf("expected a scalar value")
	default:
		*f = flex(b)
	}
	return nil
}

func (f flex) String() string { return string(f) }

// id is a record id; 0 means "none" in several FreshBooks fields.
func (f flex) id() string {
	if f == "0" {
		return ""
	}
	return string(f)
}

func first(vals ...flex) string {
	for _, v := range vals {
		if v.id() != "" {
			return v.id()
		}
	}
	return ""
}

// amount is FreshBooks money: {"amount":"123.45","code":"USD"}.
type amount struct {
	Amount flex   `json:"amount"`
	Code   string `json:"code"`
}

// cents parses the amount. A missing amount is zero. Any code other than USD
// is an error: the app is single-currency.
func (a *amount) cents() (int64, error) {
	if a == nil || a.Amount == "" {
		return 0, nil
	}
	if a.Code != "USD" {
		return 0, fmt.Errorf("currency %q is not supported (USD only)", a.Code)
	}
	c, err := money.Parse(a.Amount.String())
	if err != nil {
		return 0, fmt.Errorf("amount is not a valid dollar amount")
	}
	return c, nil
}

type clientRec struct {
	ID           flex   `json:"id"`
	Organization string `json:"organization"`
	First        string `json:"fname"`
	Last         string `json:"lname"`
	Email        string `json:"email"`
	VisState     int    `json:"vis_state"`
	Street       string `json:"p_street"`
	Street2      string `json:"p_street2"`
	City         string `json:"p_city"`
	Province     string `json:"p_province"`
	Code         string `json:"p_code"`
	Country      string `json:"p_country"`
}

type projectRec struct {
	ID       flex   `json:"id"`
	Title    string `json:"title"`
	ClientID flex   `json:"client_id"`
	Rate     flex   `json:"rate"`
	VisState int    `json:"vis_state"`
}

type categoryRec struct {
	ID         flex   `json:"id"`
	CategoryID flex   `json:"categoryid"`
	Name       string `json:"category"`
}

type lineRec struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Qty         flex    `json:"qty"`
	UnitCost    *amount `json:"unit_cost"`
	Amount      *amount `json:"amount"`
	TaxName1    string  `json:"taxName1"`
	TaxAmount1  flex    `json:"taxAmount1"`
	TaxName2    string  `json:"taxName2"`
	TimeEntries []flex  `json:"modern_time_entries"`
}

type invoiceRec struct {
	ID            flex      `json:"id"`
	InvoiceID     flex      `json:"invoiceid"`
	Number        string    `json:"invoice_number"`
	CreateDate    string    `json:"create_date"`
	DueDate       string    `json:"due_date"`
	CustomerID    flex      `json:"customerid"`
	V3Status      string    `json:"v3_status"`
	VisState      int       `json:"vis_state"`
	Amount        *amount   `json:"amount"`
	Notes         string    `json:"notes"`
	DiscountValue flex      `json:"discount_value"`
	Lines         []lineRec `json:"lines"`
}

type paymentRec struct {
	ID        flex    `json:"id"`
	PaymentID flex    `json:"paymentid"`
	InvoiceID flex    `json:"invoiceid"`
	Date      string  `json:"date"`
	Amount    *amount `json:"amount"`
	Type      string  `json:"type"`
	Note      string  `json:"note"`
	VisState  int     `json:"vis_state"`
}

type expenseRec struct {
	ID         flex    `json:"id"`
	ExpenseID  flex    `json:"expenseid"`
	Date       string  `json:"date"`
	Vendor     string  `json:"vendor"`
	CategoryID flex    `json:"categoryid"`
	Amount     *amount `json:"amount"`
	Notes      string  `json:"notes"`
	ClientID   flex    `json:"clientid"`
	HasReceipt bool    `json:"has_receipt"`
	ProfileID  flex    `json:"profileid"`
	TaxName1   string  `json:"taxName1"`
	TaxName2   string  `json:"taxName2"`
	VisState   int     `json:"vis_state"`
}

type profileRec struct {
	ID         flex    `json:"id"`
	ProfileID  flex    `json:"profileid"`
	Vendor     string  `json:"vendor"`
	CategoryID flex    `json:"categoryid"`
	Amount     *amount `json:"amount"`
	Notes      string  `json:"notes"`
	ClientID   flex    `json:"clientid"`
	Frequency  string  `json:"frequency"`
	StartDate  string  `json:"start_date"`
	EndDate    string  `json:"end_date"`
	IsInfinite bool    `json:"is_infinite"`
	TaxName1   string  `json:"taxName1"`
	TaxName2   string  `json:"taxName2"`
}

type timeRec struct {
	ID             flex      `json:"id"`
	LocalStartedAt string    `json:"local_started_at"`
	Duration       flex      `json:"duration"`
	ClientID       flex      `json:"client_id"`
	ProjectID      flex      `json:"project_id"`
	Note           string    `json:"note"`
	Billable       bool      `json:"billable"`
	Internal       bool      `json:"internal"`
	Active         bool      `json:"active"`
	Timer          *timerRec `json:"timer"`
}

type timerRec struct {
	IsRunning bool `json:"is_running"`
}

// skipReason says why an entry is not imported, or "" if it is. Every entry in
// the real data has active=true; "running" is timer.is_running.
func (t timeRec) skipReason() string {
	switch {
	case t.Timer != nil && t.Timer.IsRunning:
		return "running timer"
	case !t.Active:
		return "inactive"
	case t.Internal:
		return "internal time"
	}
	return ""
}

type incomeRec struct {
	IncomeID     flex    `json:"incomeid"`
	ID           flex    `json:"id"`
	Amount       *amount `json:"amount"`
	Date         string  `json:"date"`
	Source       string  `json:"source"`
	CategoryName string  `json:"category_name"`
	PaymentType  string  `json:"payment_type"`
	Note         string  `json:"note"`
	VisState     int     `json:"vis_state"`
}

// Raw is the records of one fetch, still as JSON. Mapping and reconciling each
// decode them separately, so one cannot hide a mistake in the other.
type Raw struct {
	Clients, Projects, Categories, Invoices, Payments   []json.RawMessage
	Expenses, ExpenseProfiles, TimeEntries, OtherIncome []json.RawMessage
}

// Load reads the files Fetch wrote. Every file must exist.
func Load(dir string) (*Raw, error) {
	var r Raw
	for file, dst := range map[string]*[]json.RawMessage{
		FileClients: &r.Clients, FileProjects: &r.Projects, FileCategories: &r.Categories,
		FileInvoices: &r.Invoices, FilePayments: &r.Payments, FileExpenses: &r.Expenses,
		FileExpenseProfiles: &r.ExpenseProfiles, FileTimeEntries: &r.TimeEntries, FileOtherIncome: &r.OtherIncome,
	} {
		b, err := os.ReadFile(filepath.Join(dir, file+".json"))
		if err != nil {
			return nil, fmt.Errorf("%w (run fetch first)", err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			return nil, fmt.Errorf("%s.json: not a JSON array of records", file)
		}
	}
	return &r, nil
}

// decode reads every record into T. Errors name the position, never the contents.
func decode[T any](file string, recs []json.RawMessage) ([]T, error) {
	out := make([]T, len(recs))
	for i, r := range recs {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			return nil, fmt.Errorf("%s record %d: %v", file, i+1, err)
		}
	}
	return out, nil
}
