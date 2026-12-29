# ADR 0017: SeaweedFS and ClamAV for attachments

Status: accepted · Date: 2026-12-29 · Completes [ADR 0012](0012-attachments-after-scanning.md)

## Context
The specification names MinIO "or compatible". The MinIO repository is now archived and gets no security updates, so it is not acceptable for new work.

## Decision
- **Storage:** any S3-compatible service. Locally and on a single server that is SeaweedFS (Apache-2.0, actively released). The code uses only a small set of S3 operations, so a cloud provider can replace it.
- **Scanner:** ClamAV, reached only by the worker.
- **Two private buckets:** browsers upload to `quarantine` with a short-lived signed URL. The worker reads the file once, checks size, type and hash, scans those bytes, and writes **the same bytes** to `clean`. Downloads come only from `clean`.
- Allowed: PDF, JPEG and PNG up to 10 MB. The type is taken from the content, not the file name.
- If the scanner is down, files wait. Nothing is ever released unscanned.

## Consequences
The upload URL stays valid for a few minutes, so a user could replace the quarantined file after the scan. Copying the scanned bytes makes that harmless. ClamAV's documentation advises 3 to 4 GB of memory, which raises the size of the server; this is the main cost. Before slice 6, a short test must confirm that signed uploads work with the pinned SeaweedFS version behind the proxy.

## Alternatives
Garage: also maintained, but AGPL. Sending files through the API: simpler, but the specification asks for signed uploads and large bodies would occupy the API.
