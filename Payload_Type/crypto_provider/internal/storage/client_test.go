package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/wirecheck"
	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
	sdk "github.com/MythicMeta/MythicContainer/rabbitmq"
)

type callerFunc func(context.Context, string, []byte) ([]byte, error)

func (f callerFunc) Call(ctx context.Context, route string, body []byte) ([]byte, error) {
	return f(ctx, route, body)
}

func responseBytes(t *testing.T, response response) []byte {
	t.Helper()
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func decodeRequest(t *testing.T, route string, body []byte) request {
	t.Helper()
	if route != Route {
		t.Fatalf("wrong storage route: %q", route)
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	if req.APIVersion != wire.APIVersion || req.RequestID == "" || req.ProviderName != "example_crypto" {
		t.Fatalf("invalid storage request: %#v", req)
	}
	return req
}

func newTestClient(t *testing.T, call callerFunc) *Client {
	t.Helper()
	client, err := New(call, "example_crypto")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestStorageClientTypedMethodsAndBinaryState(t *testing.T) {
	key := wire.StateKey{Namespace: "server", StateID: "owner-1"}
	blob := []byte{0, 255, 128, 1, 0}
	digest := strings.Repeat("a", 64)
	commit := wire.CommitRequest{Namespace: key.Namespace,
		Expect: []wire.Expectation{{StateID: key.StateID, Revision: 4}, {StateID: "marker", Revision: 2}, {StateID: "new", Absent: true}},
		Writes: []wire.StateWrite{{StateID: key.StateID, StateBlob: blob}, {StateID: "new", StateBlob: []byte{}}},
		Result: &wire.ResultRecord{StateID: key.StateID, RequestID: "immutable-id", InputDigest: digest, Result: json.RawMessage(`{"message":"AP8="}`)}}
	seen := map[string]bool{}
	client := newTestClient(t, func(_ context.Context, route string, body []byte) ([]byte, error) {
		req := decodeRequest(t, route, body)
		if seen[req.RequestID] {
			t.Fatal("outer storage request ID was reused")
		}
		seen[req.RequestID] = true
		var result any
		switch req.Method {
		case "load":
			result = wire.StoredState{StateKey: key, StateBlob: blob, ProviderJSON: json.RawMessage(`{}`), Revision: 4}
		case "commit":
			var input wire.CommitRequest
			if err := json.Unmarshal(req.Input, &input); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(input, commit) {
				t.Fatalf("commit input changed: %+v", input)
			}
			result = wire.CommitResult{Revisions: []wire.RowRevision{{StateID: key.StateID, Revision: 5}, {StateID: "new", Revision: 1}}, Result: input.Result.Result}
		case "get_result":
			result = wire.OperationResult{StateKey: key, RequestID: "immutable-id", InputDigest: digest, Revision: 5, Result: json.RawMessage(`{"message":"AP8="}`)}
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return responseBytes(t, response{APIVersion: wire.APIVersion, RequestID: req.RequestID, ProviderName: req.ProviderName, Success: true, Result: encoded}), nil
	})
	loaded, err := client.Load(context.Background(), key)
	if err != nil || string(loaded.StateBlob) != string(blob) || loaded.Revision != 4 {
		t.Fatalf("load: %#v %v", loaded, err)
	}
	if committed, err := client.Commit(context.Background(), commit); err != nil || committed.Revisions[1].Revision != 1 {
		t.Fatalf("commit: %+v %v", committed, err)
	}
	if _, err = client.LookupResult(context.Background(), wire.LookupResultRequest{StateKey: key, RequestID: "immutable-id", InputDigest: digest}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 {
		t.Fatalf("expected three calls, got %d", len(seen))
	}
}

// A commit reply must answer the request: a result exactly when one was sent,
// and one revision per write that follows its expectation.
func TestStorageClientRejectsCommitRepliesThatDoNotMatch(t *testing.T) {
	commit := wire.CommitRequest{Namespace: "ns", Expect: []wire.Expectation{{StateID: "a", Revision: 3}, {StateID: "b", Absent: true}},
		Writes: []wire.StateWrite{{StateID: "a"}, {StateID: "b"}},
		Result: &wire.ResultRecord{StateID: "a", RequestID: "r", InputDigest: strings.Repeat("a", 64), Result: json.RawMessage(`{}`)}}
	valid := wire.CommitResult{Revisions: []wire.RowRevision{{StateID: "a", Revision: 4}, {StateID: "b", Revision: 1}}, Result: json.RawMessage(`{}`)}
	if err := ValidateCommitResult(commit, valid); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCommitResult(commit, wire.CommitResult{Revisions: []wire.RowRevision{}, Result: json.RawMessage(`{"saved":1}`), Cached: true}); err != nil {
		t.Fatalf("cached reply: %v", err)
	}
	for name, mutate := range map[string]func(*wire.CommitResult){
		"missing result":   func(r *wire.CommitResult) { r.Result = nil },
		"missing revision": func(r *wire.CommitResult) { r.Revisions = r.Revisions[:1] },
		"wrong order":      func(r *wire.CommitResult) { r.Revisions[0], r.Revisions[1] = r.Revisions[1], r.Revisions[0] },
		"skipped revision": func(r *wire.CommitResult) { r.Revisions[0].Revision = 5 },
		"created at two":   func(r *wire.CommitResult) { r.Revisions[1].Revision = 2 },
		"cached with rows": func(r *wire.CommitResult) { r.Cached = true },
		"invalid result":   func(r *wire.CommitResult) { r.Result = json.RawMessage(`{`) },
	} {
		t.Run(name, func(t *testing.T) {
			reply := valid
			reply.Revisions = append([]wire.RowRevision(nil), valid.Revisions...)
			mutate(&reply)
			if err := ValidateCommitResult(commit, reply); err == nil {
				t.Fatal("mismatched commit reply accepted")
			}
		})
	}
	withoutResult := commit
	withoutResult.Result = nil
	if err := ValidateCommitResult(withoutResult, valid); err == nil {
		t.Fatal("result accepted for a commit that sent none")
	}
}

func TestStorageClientRejectsInvalidRequestsBeforeSending(t *testing.T) {
	client := newTestClient(t, func(context.Context, string, []byte) ([]byte, error) {
		t.Fatal("invalid request was sent")
		return nil, nil
	})
	if _, err := client.Commit(context.Background(), wire.CommitRequest{Namespace: "ns"}); !errors.Is(err, wirecheck.ErrInvalidInput) {
		t.Fatalf("empty commit: %v", err)
	}
	if _, err := client.Load(context.Background(), wire.StateKey{Namespace: "ns", StateID: "bad id"}); !errors.Is(err, wirecheck.ErrInvalidInput) {
		t.Fatalf("invalid key: %v", err)
	}
}

func TestStorageClientRejectsMalformedOrMismatchedReplies(t *testing.T) {
	for _, name := range []string{"missing correlation", "malformed JSON", "request id", "provider name", "api version", "contradiction", "missing result", "wrong state", "zero revision"} {
		t.Run(name, func(t *testing.T) {
			client := newTestClient(t, func(_ context.Context, route string, body []byte) ([]byte, error) {
				req := decodeRequest(t, route, body)
				res := response{APIVersion: wire.APIVersion, RequestID: req.RequestID, ProviderName: req.ProviderName, Success: true, Result: json.RawMessage(`{"namespace":"server","state_id":"owner-1","state_blob":"AA==","provider_json":{},"revision":1}`)}
				switch name {
				case "missing correlation":
					return []byte(`{"success":false,"error":"unauthorized"}`), nil
				case "request id":
					res.RequestID = "another-request"
				case "provider name":
					res.ProviderName = "another-provider"
				case "api version":
					res.APIVersion++
				case "contradiction":
					res.Error = &wire.StorageFailure{Code: "not_found"}
				case "missing result":
					res.Result = nil
				case "wrong state":
					res.Result = json.RawMessage(`{"namespace":"other","state_id":"owner-1","state_blob":"AA==","provider_json":{},"revision":1}`)
				case "zero revision":
					res.Result = json.RawMessage(`{"namespace":"server","state_id":"owner-1","state_blob":"AA==","provider_json":{},"revision":0}`)
				}
				reply := responseBytes(t, res)
				if name == "malformed JSON" {
					reply = []byte("{")
				}
				return reply, nil
			})
			if _, err := client.Load(context.Background(), wire.StateKey{Namespace: "server", StateID: "owner-1"}); err == nil {
				t.Fatal("accepted invalid reply")
			}
		})
	}
}

func TestStorageClientMapsCorrelatedFailures(t *testing.T) {
	for code, sentinel := range map[string]error{"not_found": wirecheck.ErrNotFound, "precondition_failed": wirecheck.ErrPreconditionFailed, "request_conflict": wirecheck.ErrRequestConflict, "invalid_input": wirecheck.ErrInvalidInput, "unauthorized": ErrUnauthorized} {
		t.Run(code, func(t *testing.T) {
			client := newTestClient(t, func(_ context.Context, route string, body []byte) ([]byte, error) {
				req := decodeRequest(t, route, body)
				return responseBytes(t, response{APIVersion: wire.APIVersion, RequestID: req.RequestID, ProviderName: req.ProviderName, Error: &wire.StorageFailure{Code: code, Message: "trusted failure", StateID: "marker"}}), nil
			})
			_, err := client.Load(context.Background(), wire.StateKey{Namespace: "ns", StateID: "row"})
			if !errors.Is(err, sentinel) {
				t.Fatalf("wrong error: %v", err)
			}
			var precondition *wirecheck.PreconditionError
			if code == "precondition_failed" && (!errors.As(err, &precondition) || precondition.StateID != "marker") {
				t.Fatalf("precondition failure lost its row: %v", err)
			}
		})
	}
	client := newTestClient(t, func(_ context.Context, route string, body []byte) ([]byte, error) {
		req := decodeRequest(t, route, body)
		return responseBytes(t, response{APIVersion: wire.APIVersion, RequestID: req.RequestID, ProviderName: req.ProviderName, Error: &wire.StorageFailure{Code: "precondition_failed"}}), nil
	})
	if _, err := client.Load(context.Background(), wire.StateKey{Namespace: "ns", StateID: "row"}); err == nil || errors.Is(err, wirecheck.ErrPreconditionFailed) {
		t.Fatalf("precondition failure without a row was trusted: %v", err)
	}
}

func TestStorageClientNeverAutomaticallyRetriesUncertainCommit(t *testing.T) {
	calls := 0
	lost := errors.New("response lost after commit")
	client := newTestClient(t, func(context.Context, string, []byte) ([]byte, error) { calls++; return nil, lost })
	_, err := client.Commit(context.Background(), wire.CommitRequest{Namespace: "ns", Writes: []wire.StateWrite{{StateID: "a"}}})
	if calls != 1 || !errors.Is(err, lost) || errors.Is(err, wirecheck.ErrNotFound) {
		t.Fatalf("uncertain commit was trusted or retried: %d %v", calls, err)
	}
}

func TestStorageClientForwardsTransientSDKAuthorization(t *testing.T) {
	const token = "mctx_campaign-request"
	client := newTestClient(t, func(ctx context.Context, route string, body []byte) ([]byte, error) {
		if got, ok := sdk.AuthTokenFromContext(ctx); !ok || got != token {
			t.Fatal("storage call lost caller authorization context")
		}
		if strings.Contains(string(body), token) {
			t.Fatal("storage body retained transient authorization")
		}
		req := decodeRequest(t, route, body)
		return responseBytes(t, response{APIVersion: wire.APIVersion, RequestID: req.RequestID, ProviderName: req.ProviderName, Error: &wire.StorageFailure{Code: "not_found"}}), nil
	})
	_, err := client.Load(sdk.NewContextWithAuthToken(context.Background(), token), wire.StateKey{Namespace: "ns", StateID: "row"})
	if !errors.Is(err, wirecheck.ErrNotFound) {
		t.Fatalf("unexpected storage failure: %v", err)
	}
}
