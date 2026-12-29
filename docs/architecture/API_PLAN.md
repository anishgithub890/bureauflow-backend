# API Plan for Slices 6b and 7

Status: approved 2026-12-29. This lists every endpoint still to come. Exact schemas are added to [`openapi.yaml`](../../api/openapi.yaml) as the first step of each slice, so the frontend can start on them while the backend is built.

All conventions of the current contract apply. **K** means the call needs an `Idempotency-Key`. **V** means the body carries the `version` it is based on.

## Slice 6b: attachments

| Method and path | Permission | Notes |
|---|---|---|
| POST /attachments/initiate | write access to the document | Returns a signed upload URL |
| POST /attachments/{id}/complete | the uploader | Queues the scan |
| GET /attachments/{id}/download | read access to the document | Signed URL, valid 60 s, only for clean files |

## Slice 7
No tenant endpoints. Metrics are served on a separate internal port.
