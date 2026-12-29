# ADR 0008: One small sequential approval engine

Status: accepted · Date: 2026-12-29

## Context
Requisitions and POs both need approval, against policies that must not change mid-flight.

## Decision
Policies are published as immutable versions with ordered steps, each naming a role. Submission fixes the version. Each task stores its eligible approvers; the decision also checks current permission. New tenants get defaults: project manager for requisitions, finance approver for POs. No eligible approver is an error, never an automatic approval.

## Consequences
Simple and auditable. New staff do not join existing tasks automatically; an admin refreshes the list.

## Alternatives
Temporal or a rules language: excluded by the specification. Amount-based thresholds: a likely request, left until discovery confirms it.
