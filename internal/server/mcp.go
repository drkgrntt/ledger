package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
	"ledger/internal/mcp"
	"ledger/internal/orgctx"
	"ledger/internal/server/deps"
	"ledger/internal/server/middleware"
)

// mountMCP adds the MCP endpoint. It is outside the session middleware, so
// every check happens here, before the protocol handler sees the request.
func mountMCP(app *fiber.App, d deps.Deps, baseURL string) {
	handler := mcp.NewHandler(mcp.Config{DB: d.DB, Settings: d.Settings, Now: d.Now})
	failures := middleware.NewFailureLimiter(10, 5*time.Minute, d.Now)

	unauthorized := func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderWWWAuthenticate, "Bearer")
		return c.Status(fiber.StatusUnauthorized).SendString("A valid API token is required.")
	}
	serve := func(c *fiber.Ctx) error {
		if from := c.Get(fiber.HeaderOrigin); from != "" && !middleware.OriginMatches(baseURL, from) {
			return fiber.NewError(fiber.StatusForbidden, "Cross-origin request refused.")
		}
		if failures.Blocked(c) {
			return fiber.NewError(fiber.StatusTooManyRequests, "Too many bad tokens. Wait a few minutes.")
		}
		scheme, secret, _ := strings.Cut(c.Get(fiber.HeaderAuthorization), " ")
		if secret = strings.TrimSpace(secret); !strings.EqualFold(scheme, "Bearer") || secret == "" {
			return unauthorized(c)
		}
		token, err := apitokens.Authenticate(c.UserContext(), d.DB, secret, d.Now())
		if errors.Is(err, apitokens.ErrNoToken) {
			failures.Fail(c)
			return unauthorized(c)
		}
		if err != nil {
			return err
		}
		// A token belongs to one org. Time it logs is its maker's.
		// An org with nobody to credit can still be read; only tools that log time
		// fail.
		user, err := tokenUser(c.UserContext(), d.Auth, token)
		if err != nil && !errors.Is(err, auth.ErrNotMember) {
			return err
		}
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The request's own context is fasthttp's, which is reused after the
			// response, so give the SDK a plain one.
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			ctx = orgctx.With(ctx, token.OrgID)
			if err == nil {
				ctx = orgctx.WithUser(ctx, user)
			}
			handler.ServeHTTP(w, r.WithContext(mcp.WithWrite(ctx, token.CanWrite)))
		}))(c)
	}
	app.Get(middleware.MCPPath, serve)
	app.Post(middleware.MCPPath, serve)
	app.Delete(middleware.MCPPath, serve)
}

// tokenUser is who a token's work is credited to: its maker while they are
// still in the org, else the org's oldest owner. It names a person for records
// only; what a token may do comes from the token.
func tokenUser(ctx context.Context, a *auth.Service, t apitokens.Token) (uuid.UUID, error) {
	if t.CreatedByUserID != uuid.Nil {
		_, err := a.RoleIn(ctx, t.CreatedByUserID, t.OrgID)
		if err == nil {
			return t.CreatedByUserID, nil
		}
		if !errors.Is(err, auth.ErrNotMember) {
			return uuid.Nil, err
		}
	}
	return a.OldestOwner(ctx, t.OrgID)
}
