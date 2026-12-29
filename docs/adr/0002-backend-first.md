# ADR 0002: Build the backend first

Status: accepted (owner's choice) · Date: 2026-12-29

## Context
The specification asks for full vertical slices, including the UI. The owner chose to build the backend first.

## Decision
Each slice delivers migrations, use cases, API and tests, exercised over HTTP with real Keycloak tokens. UI work should start after slice 3, once the API for requests and approvals is stable.

## Consequences
Faster progress on the riskiest logic. Usability problems surface later, and the clickable prototype for discovery interviews needs separate effort.

## Alternatives
UI at the very end: rejected, because API mistakes would be found too late.
