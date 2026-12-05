// Package storage is the authenticated client for Mythic's generic opaque
// provider store. It never imports the Mythic server or opens its database.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/transport"
	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/wirecheck"
	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
	"github.com/google/uuid"
)

const Route = "mythic_rpc_crypto_provider_storage"

// Store is Mythic's storage RPC: load one row, commit an atomic multi-row
// change with an optional result, and look up a saved result.
type Store interface {
	Load(context.Context, wire.StateKey) (wire.StoredState, error)
	Commit(context.Context, wire.CommitRequest) (wire.CommitResult, error)
	LookupResult(context.Context, wire.LookupResultRequest) (wire.OperationResult, error)
}

// ErrUnauthorized marks Mythic's refusal of the request's authorization context.
var ErrUnauthorized = errors.New("crypto storage authorization refused")

type Client struct {
	caller transport.Caller
	name   string
}

func New(caller transport.Caller, name string) (*Client, error) {
	if caller == nil || name == "" {
		return nil, errors.New("invalid crypto storage client configuration")
	}
	if err := wirecheck.Name(name); err != nil {
		return nil, err
	}
	return &Client{caller: caller, name: name}, nil
}

type request struct {
	APIVersion   int             `json:"api_version"`
	RequestID    string          `json:"request_id"`
	ProviderName string          `json:"provider_name"`
	Method       string          `json:"method"`
	Input        json.RawMessage `json:"input"`
}

type response struct {
	APIVersion   int                  `json:"api_version"`
	RequestID    string               `json:"request_id"`
	ProviderName string               `json:"provider_name"`
	Success      bool                 `json:"success"`
	Result       json.RawMessage      `json:"result,omitempty"`
	Error        *wire.StorageFailure `json:"error,omitempty"`
}

// call invokes the SDK with a fresh RPC request ID and the caller's transient
// Mythic authorization context. Publish retries use the same JSON bytes; the
// SDK does not retry a response timeout. The immutable commit/get_result input
// ID is independent of this ID. Mismatched, malformed, or lost replies remain
// uncertain outcomes rather than trusted storage failures.
func (c *Client) call(ctx context.Context, method string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode crypto storage input: %w", err)
	}
	req := request{APIVersion: wire.APIVersion, RequestID: uuid.NewString(), ProviderName: c.name, Method: method, Input: data}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	reply, err := c.caller.Call(ctx, Route, payload)
	if err != nil {
		return fmt.Errorf("crypto storage %s outcome is uncertain: %w", method, err)
	}
	if len(reply) > transport.MaxBodyBytes {
		return errors.New("crypto storage response exceeds limit")
	}
	var result response
	if err := json.Unmarshal(reply, &result); err != nil {
		return fmt.Errorf("invalid crypto storage response: %w", err)
	}
	if result.APIVersion != wire.APIVersion || result.RequestID != req.RequestID || result.ProviderName != c.name {
		return errors.New("mismatched crypto storage response")
	}
	if !result.Success {
		if result.Error == nil || result.Error.Code == "" || len(result.Result) != 0 {
			return errors.New("invalid crypto storage failure")
		}
		return storageError(result.Error)
	}
	if result.Error != nil || len(result.Result) == 0 || string(result.Result) == "null" {
		return errors.New("invalid crypto storage success")
	}
	if err := json.Unmarshal(result.Result, output); err != nil {
		return fmt.Errorf("decode crypto storage result: %w", err)
	}
	return nil
}

func storageError(failure *wire.StorageFailure) error {
	var sentinel error
	switch failure.Code {
	case wire.StorageInvalidInput:
		sentinel = wirecheck.ErrInvalidInput
	case wire.StorageNotFound:
		sentinel = wirecheck.ErrNotFound
	case wire.StoragePreconditionFailed:
		if failure.StateID == "" {
			return errors.New("crypto storage precondition failure names no row")
		}
		return &wirecheck.PreconditionError{StateID: failure.StateID}
	case wire.StorageRequestConflict:
		sentinel = wirecheck.ErrRequestConflict
	case wire.StorageUnauthorized:
		sentinel = ErrUnauthorized
	}
	if sentinel != nil {
		return fmt.Errorf("%w: %s", sentinel, failure.Message)
	}
	return failure
}

func (c *Client) Load(ctx context.Context, input wire.StateKey) (wire.StoredState, error) {
	var output wire.StoredState
	if err := wirecheck.StateKey(input); err != nil {
		return output, err
	}
	err := c.call(ctx, "load", input, &output)
	if err == nil && (output.StateKey != input || output.Revision < 1 || len(output.StateBlob) > wirecheck.MaxStateBlobBytes ||
		len(output.ProviderJSON) > wirecheck.MaxProviderJSONBytes || !json.Valid(output.ProviderJSON)) {
		err = errors.New("invalid crypto storage state")
	}
	return output, err
}

// Commit validates the request before sending it, so an invalid request is a
// definite failure, and checks that a reply matches the request it answers.
func (c *Client) Commit(ctx context.Context, input wire.CommitRequest) (wire.CommitResult, error) {
	var output wire.CommitResult
	if err := wirecheck.Commit(input); err != nil {
		return output, err
	}
	if err := c.call(ctx, "commit", input, &output); err != nil {
		return output, err
	}
	if err := ValidateCommitResult(input, output); err != nil {
		return wire.CommitResult{}, err
	}
	return output, nil
}

// ValidateCommitResult checks that a commit reply can answer its request: a
// result exactly when one was sent, and for an applied commit one revision per
// write that follows each expectation.
func ValidateCommitResult(input wire.CommitRequest, output wire.CommitResult) error {
	invalid := errors.New("invalid crypto storage commit result")
	if (input.Result != nil) != (len(output.Result) != 0) || len(output.Result) > wirecheck.MaxResultBytes || len(output.Result) != 0 && !json.Valid(output.Result) {
		return invalid
	}
	if output.Cached {
		if input.Result == nil || len(output.Revisions) != 0 {
			return invalid
		}
		return nil
	}
	if len(output.Revisions) != len(input.Writes) {
		return invalid
	}
	expected := make(map[string]wire.Expectation, len(input.Expect))
	for _, e := range input.Expect {
		expected[e.StateID] = e
	}
	for i, revision := range output.Revisions {
		if revision.StateID != input.Writes[i].StateID || revision.Revision < 1 {
			return invalid
		}
		if e, ok := expected[revision.StateID]; ok && (e.Absent && revision.Revision != 1 || !e.Absent && revision.Revision != e.Revision+1) {
			return invalid
		}
	}
	return nil
}

func (c *Client) LookupResult(ctx context.Context, input wire.LookupResultRequest) (wire.OperationResult, error) {
	var output wire.OperationResult
	if err := wirecheck.LookupResult(input); err != nil {
		return output, err
	}
	err := c.call(ctx, "get_result", input, &output)
	if err == nil && (output.StateKey != input.StateKey || output.RequestID != input.RequestID || output.InputDigest != input.InputDigest || output.Revision < 1 || len(output.Result) == 0 || len(output.Result) > wirecheck.MaxResultBytes || !json.Valid(output.Result)) {
		err = errors.New("mismatched crypto storage operation result")
	}
	return output, err
}
