# ADR 0014: Separate repositories for backend and frontend

Status: accepted (owner's choice) · Date: 2026-12-29

## Context
The specification lays out one repository holding both applications. The owner wants to push each project to GitHub on its own.

## Decision
`bureauflow-backend` is a complete repository: code, API contract, documentation, Docker setup and CI. The frontend will be `bureauflow-frontend`. The backend owns `api/openapi.yaml`, and the frontend generates its TypeScript client from a tagged version of it.

## Consequences
Each project is pushed, tested and released separately. A change affecting both needs two pushes, and the backend must be released first. Breaking API changes therefore need more care than in one repository.

## Alternatives
One repository: simpler for changes that span both, but the projects could not be pushed individually.
