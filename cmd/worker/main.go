// Command worker processes background jobs. The outbox loop arrives in slice 3;
// until then it only connects and reports its health.
package main

import (
	"os"

	"github.com/go-chi/chi/v5"

	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/service"
)

func main() {
	os.Exit(service.Main("worker", os.Args[1:], func(chi.Router, *database.DB) {}))
}
