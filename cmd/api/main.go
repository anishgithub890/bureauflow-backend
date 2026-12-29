// Command api serves the BureauFlow HTTP API.
package main

import (
	"context"
	"os"
	"strings"
	"time"

	"bureauflow/internal/app"
	"bureauflow/internal/identity"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/ratelimit"
	"bureauflow/internal/platform/service"
	"bureauflow/internal/platform/storage"
)

func main() { os.Exit(service.Main("api", os.Args[1:], register)) }

func register(ctx context.Context, rt service.Runtime) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	redis, err := ratelimit.NewClient(cfg.RedisURL)
	if err != nil {
		return err
	}
	rt.OnStop(redis.Close)
	mailer, err := mail.NewSender(cfg.Mail)
	if err != nil {
		return err
	}
	return app.Mount(rt.Router, app.Dependencies{
		DB:            rt.DB,
		Logger:        rt.Logger,
		Authenticator: identity.NewAuthenticator(ctx, cfg.Identity, rt.DB, rt.Logger),
		Limiter:       ratelimit.New(redis, rt.Logger, time.Now),
		Mailer:        mailer,
		Files:         storage.New(cfg.Storage),
		WebBaseURL:    strings.TrimRight(cfg.WebBaseURL, "/"),
	})
}
