package server

import (
	"context"
	"errors"
	"time"

	"github.com/drkgrntt/appkit/mcpauth"
	"github.com/drkgrntt/appkit/oauth"
	"github.com/gofiber/fiber/v2"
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
	// The Origin check, bad-token limit and bearer check are appkit's mcpauth.
	serve := mcpauth.New(mcpauth.Config{
		BaseURL: baseURL,
		Now:     d.Now,
		Handler: handler,
		// A 401 points a client with no token to signing in.
		ResourceMetadata: oauth.MetadataURL(baseURL),
		Authenticate: func(ctx context.Context, secret string, now time.Time) (mcpauth.Scope, error) {
			// A token is from signing in, or an API token made by hand.
			if d.OAuth.Owns(secret) {
				grant, err := d.OAuth.Authenticate(ctx, d.DB, secret, now)
				if err != nil {
					return nil, err
				}
				return func(ctx context.Context) context.Context {
					ctx = middleware.UsageContext(ctx, d.Usage, grant.OrgID, grant.UserID)
					return mcp.WithWrite(orgctx.WithUser(orgctx.With(ctx, grant.OrgID), grant.UserID), grant.CanWrite)
				}, nil
			}
			token, err := apitokens.Authenticate(ctx, d.DB, secret, now)
			if err != nil {
				return nil, err
			}
			// A token belongs to one org. Time it logs is its maker's.
			// An org with nobody to credit can still be read; only tools that log
			// time fail.
			user, userErr := tokenUser(ctx, d.Auth, token)
			if userErr != nil && !errors.Is(userErr, auth.ErrNotMember) {
				return nil, userErr
			}
			// Usage is the maker's only, never the owner standing in for them.
			maker := uuid.Nil
			if userErr == nil && user == token.CreatedByUserID {
				maker = user
			}
			return func(ctx context.Context) context.Context {
				ctx = middleware.UsageContext(ctx, d.Usage, token.OrgID, maker)
				ctx = orgctx.With(ctx, token.OrgID)
				if userErr == nil {
					ctx = orgctx.WithUser(ctx, user)
				}
				return mcp.WithWrite(ctx, token.CanWrite)
			}, nil
		},
	})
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
