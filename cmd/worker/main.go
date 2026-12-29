// Command worker does what no request waits for: it turns events that the API stored into
// notifications, sends their emails, reminds people of late documents and
// checks uploaded files. See tasks.go for the commands an operator can run.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/caarlos0/env/v11"

	"bureauflow/internal/attachment"
	"bureauflow/internal/notification"
	"bureauflow/internal/operations"
	"bureauflow/internal/platform/background"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/scanner"
	"bureauflow/internal/platform/service"
	"bureauflow/internal/platform/storage"
)

const (
	pollInterval      = time.Second
	lease             = time.Minute // for one event or email
	fileLease         = 5 * time.Minute
	reminderInterval  = 15 * time.Minute
	reconcileInterval = 24 * time.Hour
)

// config holds the settings only the worker needs.
type config struct {
	Mail        mail.Config
	Storage     storage.Config
	WebBaseURL  string `env:"WEB_BASE_URL,required,notEmpty"`
	ScannerAddr string `env:"SCANNER_ADDR,required,notEmpty"`
}

func main() { os.Exit(run(os.Args[1:])) }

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

	files := attachment.NewChecker(rt.DB, storage.New(cfg.Storage), scanner.New(cfg.ScannerAddr), rt.Logger, fileLease)

	totals := operations.NewReconciler(rt.DB, rt.Logger, rt.Metrics)
	rt.Metrics.MustRegister(operations.NewBacklog(rt.DB, rt.Logger))

	ctx, cancel := context.WithCancel(ctx)
	tasks := operations.NewTasks(rt.Metrics)
	var running sync.WaitGroup
	repeat := func(name string, interval time.Duration, step func(context.Context) error) {
		running.Go(func() { background.Every(ctx, rt.Logger, name, interval, tasks.Track(name, step)) })
	}
	running.Go(func() { events.Run(ctx) })
	repeat("send emails", pollInterval, func(ctx context.Context) error { return background.Drain(ctx, emails.SendNext) })
	repeat("check files", pollInterval, func(ctx context.Context) error { return background.Drain(ctx, files.CheckNext) })
	repeat("send reminders", reminderInterval, func(ctx context.Context) error {
		return notification.Remind(ctx, rt.DB, time.Now())
	})
	repeat("reconcile totals", reconcileInterval, func(ctx context.Context) error {
		_, err := totals.Run(ctx)
		return err
	})
	rt.OnStop(func() error {
		cancel()
		running.Wait()
		return nil
	})
	return nil
}
