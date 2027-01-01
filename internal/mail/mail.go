// Package mail sends email through Mailgun, with appkit's sender.
package mail

import "github.com/drkgrntt/appkit/mail"

// Message, Attachment and Sender are appkit's.
type (
	Message    = mail.Message
	Attachment = mail.Attachment
	Sender     = mail.Sender
)

// FromEnv builds a sender from MG_DOMAIN, MG_KEY, MG_FROM and the optional
// MG_API_BASE. It returns nil when email is not configured.
func FromEnv() Sender { return mail.FromEnv() }
