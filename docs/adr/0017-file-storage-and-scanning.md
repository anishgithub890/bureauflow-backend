# ADR 0017: SeaweedFS and ClamAV for attachments

Status: accepted · Date: 2026-12-29 · Completes [ADR 0012](0012-attachments-after-scanning.md)

## Context
The specification names MinIO "or compatible". The MinIO repository is now archived and gets no security updates, so it is not acceptable for new work.

## Decision
- **Storage:** any S3-compatible service. Locally and on a single server that is SeaweedFS (Apache-2.0, actively released). The code uses only a small set of S3 operations, so a cloud provider can replace it.
- **Scanner:** ClamAV, reached only by the worker.
- **Two private buckets:** browsers upload to `quarantine` with a short-lived signed URL. The worker reads the file once, checks size, type and hash, scans those bytes, and writes **the same bytes** to `clean`. Downloads come only from `clean`.
- Allowed: PDF, JPEG and PNG up to 10 MB. The type is taken from the content, not the file name.
- If the scanner or storage is down, files wait, however long that takes. A file that itself cannot be checked is rejected after 10 attempts. Nothing is ever released unscanned.
- **ClamAV settings:** by default it reports password-protected PDFs, and files that unpack beyond its limits, as clean. `AlertEncryptedDoc` and `AlertExceedsMax` turn that off. Such files are rejected as `UNSCANNABLE`. PDFs that open without a password but restrict printing still pass.
- **Client:** the official AWS SDK for Go, because the MinIO client comes from the project we moved away from.
- **Separate keys:** the API's key can only write to `quarantine` and read from `clean`; the API itself only signs URLs and never contacts storage. Only the worker's key can write to `clean`. The database also lets only the worker mark a file as clean.

## Consequences
The upload URL stays valid for a few minutes, so a user could replace the quarantined file after the scan. Copying the scanned bytes makes that harmless. ClamAV's documentation advises 3 to 4 GB of memory, which raises the size of the server; this is the main cost.

The trial with the pinned SeaweedFS 4.59 passed: a signed upload accepts only the announced size and path, expired and changed URLs are refused, and browsers may upload only from the web app. The tests in `tests/files` repeat this against the real services. `make trial` repeats an upload and a download behind the production proxy.

SeaweedFS has internal ports without authentication. They listen only inside its own container; only the S3 port is reachable.

## Alternatives
Garage: also maintained, but AGPL. Sending files through the API: simpler, but the specification asks for signed uploads and large bodies would occupy the API.
