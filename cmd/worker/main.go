// Command worker processes background jobs. The outbox loop arrives in slice 3;
// until then it only connects and reports its health.
package main

import (
	"context"
	"os"

	"bureauflow/internal/platform/service"
)

func main() {
	os.Exit(service.Main("worker", os.Args[1:], func(context.Context, service.Runtime) error { return nil }))
}
