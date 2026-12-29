# ADR 0018: Metrics with Prometheus, optional traces

Status: accepted · Date: 2026-12-29

## Context
The specification asks for OpenTelemetry, Prometheus and Grafana. The pilot runs on one server, so every extra program costs memory.

## Decision
- Metrics use the Prometheus client directly. Traces use OpenTelemetry and are off unless an address is set.
- The worker measures its queues when Prometheus asks, straight from the database. The numbers are then right even if the worker's tasks hang.
- Totals are compared inside a database function that returns only record IDs. The worker's role still cannot read amounts.
- Jaeger keeps traces in memory only. Logs stay with Docker; Loki is left out.

## Consequences
Metrics have no history before the monitoring starts, and traces are lost on a restart. Alerts run on the same server as the app, so something outside must check that the server is alive.

## Alternatives
OpenTelemetry for metrics as well: one more layer with no benefit here. Tempo and Loki: more memory and more to operate than a pilot needs.
