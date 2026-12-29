// Command api serves the BureauFlow HTTP API.
package main

import (
	"os"

	"github.com/go-chi/chi/v5"

	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/service"
)

func main() { os.Exit(service.Main("api", os.Args[1:], registerRoutes)) }

// registerRoutes is the composition root. Modules are wired here from slice 2 on.
func registerRoutes(chi.Router, *database.DB) {}
