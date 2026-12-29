// Package mail sends plain-text email over SMTP.
package mail

import (
	"context"
	"errors"
	"fmt"
	"time"

	gomail "github.com/wneessen/go-mail"
)

const sendTimeout = 10 * time.Second

// Config describes the SMTP server.
type Config struct {
	Host     string `env:"SMTP_HOST,required,notEmpty"`
	Port     int    `env:"SMTP_PORT" envDefault:"587"`
	Username string `env:"SMTP_USERNAME"`
	Password string `env:"SMTP_PASSWORD"`
	From     string `env:"SMTP_FROM,required,notEmpty"`
	// AllowPlaintext is for the local mail catcher only.
	AllowPlaintext bool `env:"SMTP_ALLOW_PLAINTEXT" envDefault:"false"`
}

// Message is a plain-text email.
type Message struct{ To, Subject, Text string }

// Sender sends messages through one SMTP server.
type Sender struct {
	client *gomail.Client
	from   string
}

// NewSender prepares a sender. It does not connect yet.
func NewSender(cfg Config) (*Sender, error) {
	policy := gomail.TLSMandatory
	if cfg.AllowPlaintext {
		policy = gomail.TLSOpportunistic
	}
	options := []gomail.Option{gomail.WithPort(cfg.Port), gomail.WithTLSPolicy(policy), gomail.WithTimeout(sendTimeout)}
	if cfg.Username != "" {
		options = append(options, gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
			gomail.WithUsername(cfg.Username), gomail.WithPassword(cfg.Password))
	}
	client, err := gomail.NewClient(cfg.Host, options...)
	if err != nil {
		return nil, fmt.Errorf("configure SMTP: %w", err)
	}
	return &Sender{client: client, from: cfg.From}, nil
}

// Send delivers one message or returns an error.
func (s *Sender) Send(ctx context.Context, message Message) error {
	msg := gomail.NewMsg()
	if err := msg.From(s.from); err != nil {
		return fmt.Errorf("set sender: %w", err)
	}
	if err := msg.To(message.To); err != nil {
		return errors.New("set recipient: not a valid address")
	}
	msg.Subject(message.Subject)
	msg.SetBodyString(gomail.TypeTextPlain, message.Text)
	if err := s.client.DialAndSendWithContext(ctx, msg); err != nil {
		return fmt.Errorf("send email: %w", withoutRecipient(err))
	}
	return nil
}

// withoutRecipient keeps the reason and drops addresses and server replies, which often
// repeat them, because errors are logged.
func withoutRecipient(err error) error {
	var failure *gomail.SendError
	if !errors.As(err, &failure) {
		return err
	}
	return fmt.Errorf("%s (SMTP code %d, temporary: %t)", failure.Reason, failure.ErrorCode(), failure.IsTemp())
}
