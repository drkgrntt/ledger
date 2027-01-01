package middleware

import (
	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/theme"
)

// Theme passes the theme cookie to the views, signed in or not.
func Theme() fiber.Handler { return theme.Middleware() }
