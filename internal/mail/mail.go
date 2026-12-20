// Package mail sends email through Mailgun.
package mail

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/mailgun/mailgun-go/v4"
)

// Message is one plain-text email to one recipient.
type Message struct {
	To, ReplyTo, Subject, Text string
	Attachment                 *Attachment
}

// Attachment is a file sent with a message.
type Attachment struct {
	Name string
	Data []byte
}

// Sender hands a message to a mail provider. A nil error means the provider
// accepted it.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

type mailgunSender struct {
	mg   *mailgun.MailgunImpl
	from string
}

// FromEnv builds a sender from MG_DOMAIN, MG_KEY, MG_FROM and the optional
// MG_API_BASE. It returns nil when email is not configured.
func FromEnv() Sender {
	domain, key, from := os.Getenv("MG_DOMAIN"), os.Getenv("MG_KEY"), os.Getenv("MG_FROM")
	if domain == "" || key == "" || from == "" {
		if domain != "" || key != "" || from != "" {
			slog.Warn("email is off: MG_DOMAIN, MG_KEY and MG_FROM must all be set")
		}
		return nil
	}
	mg := mailgun.NewMailgun(domain, key)
	if base := os.Getenv("MG_API_BASE"); base != "" {
		mg.SetAPIBase(strings.TrimRight(base, "/"))
	}
	return mailgunSender{mg: mg, from: from}
}

func (s mailgunSender) Send(ctx context.Context, m Message) error {
	msg := mailgun.NewMessage(s.from, m.Subject, m.Text, m.To)
	if m.ReplyTo != "" {
		msg.SetReplyTo(m.ReplyTo)
	}
	if m.Attachment != nil {
		msg.AddBufferAttachment(m.Attachment.Name, m.Attachment.Data)
	}
	_, _, err := s.mg.Send(ctx, msg)
	return err
}
