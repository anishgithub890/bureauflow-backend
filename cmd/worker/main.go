// Command worker does what no request waits for: it turns events that the API stored into
// notifications, sends their emails and reminds people of late documents.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/caarlos0/env/v11"

	"bureauflow/internal/notification"
	"bureauflow/internal/platform/background"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/service"
)

const (
	pollInterval     = time.Second
	lease            = time.Minute // for one event or email
	reminderInterval = 15 * time.Minute
)

// config holds the settings only the worker needs.
type config struct {
	Mail       mail.Config
	WebBaseURL string `env:"WEB_BASE_URL,required,notEmpty"`
}

func main() { os.Exit(service.Main("worker", os.Args[1:], register)) }

func register(ctx context.Context, rt service.Runtime) error {
	cfg, err := env.ParseAs[config]()
	if err != nil {
		return fmt.Errorf("load worker configuration: %w", err)
	}
	mailer, err := mail.NewSender(cfg.Mail)
	if err != nil {
		return err
	}
	events := outbox.NewWorker(rt.DB, rt.Logger, notification.Handle, pollInterval, lease)
	emails := notification.NewEmailSender(rt.DB, mailer, rt.Logger, strings.TrimRight(cfg.WebBaseURL, "/"), lease)

	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() { events.Run(ctx) })
	running.Go(func() {
		background.Every(ctx, rt.Logger, "send emails", pollInterval, func(ctx context.Context) error {
			return background.Drain(ctx, emails.SendNext)
		})
	})
	running.Go(func() {
		background.Every(ctx, rt.Logger, "send reminders", reminderInterval, func(ctx context.Context) error {
			return notification.Remind(ctx, rt.DB, time.Now())
		})
	})
	rt.OnStop(func() error {
		cancel()
		running.Wait()
		return nil
	})
	return nil
}
