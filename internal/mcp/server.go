// Package mcp exposes the domain packages as MCP tools. Tools parse input, call
// the domain and shape the result: no SQL and no rules of their own. There are
// deliberately no tools that delete or send; those that overwrite or retire a
// record are marked destructive.
package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/drkgrntt/appkit/usage"
	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/money"
	"ledger/internal/settings"
)

// callTimeout bounds one tool call.
const callTimeout = 30 * time.Second

const (
	pageSize = 50
	maxPage  = 100_000
)

// Config is what the tools need.
type Config struct {
	DB       *sql.DB
	Settings *settings.Store
	Now      func() time.Time
}

type tools struct{ Config }

type writeKey struct{}

// WithWrite marks a request as coming from a token that may write.
func WithWrite(ctx context.Context, canWrite bool) context.Context {
	return context.WithValue(ctx, writeKey{}, canWrite)
}

// NewHandler serves MCP over streamable HTTP. It does no authentication: the
// caller must do that and mark writers with WithWrite. Unmarked requests are
// read-only. A read-only server has no write tools at all.
func NewHandler(cfg Config) http.Handler {
	t := tools{cfg}
	reader, writer := t.newServer(false), t.newServer(true)
	return sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		if ok, _ := r.Context().Value(writeKey{}).(bool); ok {
			return writer
		}
		return reader
	}, &sdk.StreamableHTTPOptions{
		// Plain request and response: fasthttp cannot stream through the bridge.
		Stateless:    true,
		JSONResponse: true,
		// Every request carries a bearer token and the Origin is checked, so the
		// loopback Host check would only break the proxy in front.
		DisableLocalhostProtection:   true,
		MaxRequestBodyBytes:          1 << 20,
		PropagateRequestCancellation: true,
	})
}

func (t tools) newServer(canWrite bool) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "ledger", Version: "1"}, &sdk.ServerOptions{
		Instructions: "Bookkeeping for one business: time, invoices, expenses and mileage. " +
			"Money and quantities are decimal strings such as \"1234.50\". Dates are YYYY-MM-DD. " +
			"Nothing here can delete records or send anything, but voiding an invoice and " +
			"changing existing records cannot be undone.",
	})
	// Tools run on the SDK's goroutines, out of reach of Fiber's recover.
	s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (res sdk.Result, err error) {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("mcp panic", "method", method, "panic", p, "stack", string(debug.Stack()))
					err = errors.New("something went wrong")
				}
			}()
			return next(ctx, method, req)
		}
	})
	t.addReadTools(s)
	t.addReportTools(s)
	t.addAdminReadTools(s)
	if canWrite {
		t.addWriteTools(s)
		t.addAdminWriteTools(s)
	}
	return s
}

// add registers a tool, keeping internal error text away from the client.
func add[In any](s *sdk.Server, name, description string, readOnly bool, fn func(context.Context, In) (any, error)) {
	register(s, name, description, readOnly, false, fn)
}

// addDestructive registers a write that overwrites or retires a record, so
// clients can ask before running it.
func addDestructive[In any](s *sdk.Server, name, description string, fn func(context.Context, In) (any, error)) {
	register(s, name, description, false, true, fn)
}

func register[In any](s *sdk.Server, name, description string, readOnly, destructive bool, fn func(context.Context, In) (any, error)) {
	sdk.AddTool(s, &sdk.Tool{
		Name:        name,
		Description: description,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		out, err := fn(ctx, in)
		if err == nil {
			usage.CountTool(ctx, name)
			return nil, out, nil
		}
		if msg, ok := apperr.Message(err); ok {
			return nil, nil, errors.New(msg)
		}
		if errors.Is(err, apperr.ErrNotFound) {
			return nil, nil, errors.New("not found")
		}
		slog.Error("mcp tool failed", "tool", name, "error", err)
		return nil, nil, errors.New("something went wrong")
	})
}

// amount is money in both forms.
type amount struct {
	Cents     int64  `json:"cents"`
	Formatted string `json:"formatted"`
}

func cash(cents int64) amount { return amount{cents, money.Format(cents)} }

func (t tools) today(ctx context.Context) (dates.Date, error) {
	loc, err := t.Settings.Location(ctx)
	if err != nil {
		return dates.Date{}, err
	}
	return dates.Today(t.Now(), loc), nil
}

// day parses an optional date; blank gives fallback.
func day(field, s string, fallback dates.Date) (dates.Date, error) {
	if s = strings.TrimSpace(s); s == "" {
		return fallback, nil
	}
	d, err := dates.Parse(s)
	if err != nil {
		return d, apperr.Invalid(field + " must be a date such as 2026-03-31.")
	}
	return d, nil
}

// id parses an optional id; blank gives uuid.Nil.
func id(field, s string) (uuid.UUID, error) {
	if s = strings.TrimSpace(s); s == "" {
		return uuid.Nil, nil
	}
	v, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Invalid(field + " is not a valid id.")
	}
	return v, nil
}

// requiredID is id, but blank is an error.
func requiredID(field, s string) (uuid.UUID, error) {
	v, err := id(field, s)
	if err == nil && v == uuid.Nil {
		err = apperr.Invalid(field + " is required.")
	}
	return v, err
}

func cents(field, s string) (int64, error) {
	v, err := money.Parse(s)
	if err != nil {
		return 0, apperr.Invalid(fmt.Sprintf("%s must be an amount such as \"1234.50\".", field))
	}
	return v, nil
}

// optionalCents is cents, but blank is zero.
func optionalCents(field, s string) (int64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return cents(field, s)
}

// slicePage cuts one page out of an already bounded list.
func slicePage[T any](all []T, page int) (items []T, number int, more bool) {
	number = min(max(page, 1), maxPage)
	start := min((number-1)*pageSize, len(all))
	end := min(start+pageSize, len(all))
	return all[start:end], number, end < len(all)
}

type list struct {
	Items   any  `json:"items"`
	Page    int  `json:"page"`
	HasMore bool `json:"has_more"`
}
