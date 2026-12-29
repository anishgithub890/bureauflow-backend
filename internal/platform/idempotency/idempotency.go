// Package idempotency makes a retried request return the first response instead of acting
// twice. See ADR 0009.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency/store"
)

// Request identifies one attempt.
type Request struct {
	Scope     database.Scope
	Operation string
	Key       string
	// Content is everything the client sent, including the ID in the path. Using the key
	// again with different content is refused.
	Content any
}

// Do runs work once per key. A repeat waits for the first attempt and returns its stored
// response. If work fails, the whole transaction rolls back, including the key.
func Do[T any](ctx context.Context, tx pgx.Tx, request Request, work func() (T, error)) (T, error) {
	var none T
	hash, err := fingerprint(request.Content)
	if err != nil {
		return none, err
	}
	queries := store.New(tx)
	claimed, err := queries.Claim(ctx, store.ClaimParams{
		OrganizationID: request.Scope.OrganizationID, ActorID: request.Scope.UserID,
		Operation: request.Operation, Key: request.Key, RequestHash: hash,
	})
	if err != nil {
		return none, fmt.Errorf("claim idempotency key: %w", err)
	}
	if claimed == 0 {
		return replay[T](ctx, queries, request, hash)
	}
	response, err := work()
	if err != nil {
		return none, err
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return none, fmt.Errorf("encode response: %w", err)
	}
	err = queries.SaveResponse(ctx, store.SaveResponseParams{
		Response: raw, OrganizationID: request.Scope.OrganizationID, ActorID: request.Scope.UserID,
		Operation: request.Operation, Key: request.Key,
	})
	if err != nil {
		return none, fmt.Errorf("store response: %w", err)
	}
	return response, nil
}

func replay[T any](ctx context.Context, queries *store.Queries, request Request, hash []byte) (T, error) {
	var response T
	stored, err := queries.Stored(ctx, store.StoredParams{
		OrganizationID: request.Scope.OrganizationID, ActorID: request.Scope.UserID,
		Operation: request.Operation, Key: request.Key,
	})
	if err != nil {
		return response, fmt.Errorf("load stored response: %w", err)
	}
	if !bytes.Equal(stored.RequestHash, hash) {
		return response, apperr.Conflict("idempotency_key_reused", "This Idempotency-Key was used for a different request.")
	}
	if err := json.Unmarshal(stored.Response, &response); err != nil {
		return response, fmt.Errorf("decode stored response: %w", err)
	}
	return response, nil
}

func fingerprint(content any) ([]byte, error) {
	raw, err := json.Marshal(content)
	if err != nil {
		return nil, fmt.Errorf("fingerprint request: %w", err)
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}
