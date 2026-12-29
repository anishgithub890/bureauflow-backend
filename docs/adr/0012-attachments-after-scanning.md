# ADR 0012: No file uploads until scanning works

Status: accepted · Date: 2026-12-29

## Context
The pilot wants delivery evidence in slice 5, but the specification requires malware scanning before accepting untrusted files.

## Decision
Receipts store a delivery note reference and remarks as text. File upload, scanning and signed downloads arrive together in slice 6. The storage product is chosen then, after checking current licensing and maintenance of MinIO and its alternatives.

## Consequences
No unsafe interim path. Photos of delivery notes stayed outside the system until slice 6b added attachments ([ADR 0017](0017-file-storage-and-scanning.md)).

## Alternatives
Accepting unscanned files internally: rejected; such shortcuts tend to reach customers.
