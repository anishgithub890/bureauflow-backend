# ADR 0013: Rate limiting when Redis is down

Status: accepted · Date: 2026-12-29

## Context
Redis holds rate limits. Its failure must not remove protection, or stop all purchasing.

## Decision
Creating organizations and creating or accepting invitations return 503 while Redis is down. Everything else falls back to a stricter limiter inside each process. An alert fires in both cases.

## Consequences
Purchasing continues. The fallback counts per process, so limits are approximate with more than one API instance.

## Alternatives
Refusing all requests: makes Redis a single point of failure. Allowing all: removes protection exactly when it may be under attack.
