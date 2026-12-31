// Package mail sends email through Mailgun.
package mail

import (
	"context"
	"log/slog"
	netmail "net/mail"
	"os"
	"strings"
	"unicode"

	"github.com/mailgun/mailgun-go/v4"
)

// Message is one plain-text email to one recipient.
type Message struct {
	To, ReplyTo, Subject, Text string
	// FromName is shown as the sender's name, on the server's own address. ""
	// keeps the configured From as it is.
	FromName   string
	Attachment *Attachment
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

// fromHeader puts name in front of the configured address. The address itself
// never changes, and net/mail quotes or encodes the name, so it cannot add an
// address or a header.
func (s mailgunSender) fromHeader(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name))
	if name == "" {
		return s.from
	}
	a, err := netmail.ParseAddress(s.from)
	if err != nil {
		return s.from
	}
	a.Name = name
	return a.String()
}

func (s mailgunSender) Send(ctx context.Context, m Message) error {
	msg := mailgun.NewMessage(s.fromHeader(m.FromName), m.Subject, m.Text, m.To)
	if m.ReplyTo != "" {
		msg.SetReplyTo(m.ReplyTo)
	}
	if m.Attachment != nil {
		msg.AddBufferAttachment(m.Attachment.Name, m.Attachment.Data)
	}
	_, _, err := s.mg.Send(ctx, msg)
	return err
}
