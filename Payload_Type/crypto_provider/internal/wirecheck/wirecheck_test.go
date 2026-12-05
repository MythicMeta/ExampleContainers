package wirecheck

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
	"github.com/google/uuid"
)

func TestName(t *testing.T) {
	for _, name := range []string{"example_crypto", "a", "provider-1.test_x", strings.Repeat("a", 128)} {
		if err := Name(name); err != nil {
			t.Fatalf("name %q refused: %v", name, err)
		}
	}
	for _, name := range []string{"", "-lead", "bad name", "bad:name", strings.Repeat("a", 129)} {
		if Name(name) == nil {
			t.Fatalf("name %q accepted", name)
		}
	}
}

func TestCapabilities(t *testing.T) {
	valid := wire.Capabilities{APIVersion: 1, Schemes: []string{"fixture"}, Establishment: "single_round", SessionPersistence: "durable", MaxMessageBytes: 4096, ResultRetentionSeconds: 3600}
	if err := Capabilities(valid); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*wire.Capabilities){
		"version":         func(c *wire.Capabilities) { c.APIVersion++ },
		"establishment":   func(c *wire.Capabilities) { c.Establishment = "unknown" },
		"persistence":     func(c *wire.Capabilities) { c.SessionPersistence = "unknown" },
		"duplicate":       func(c *wire.Capabilities) { c.Schemes = []string{"fixture", "fixture"} },
		"invalid name":    func(c *wire.Capabilities) { c.Schemes = []string{"bad:name"} },
		"empty schemes":   func(c *wire.Capabilities) { c.Schemes = nil },
		"message size":    func(c *wire.Capabilities) { c.MaxMessageBytes = 0 },
		"message limit":   func(c *wire.Capabilities) { c.MaxMessageBytes = MaxMessageBytes + 1 },
		"short retention": func(c *wire.Capabilities) { c.ResultRetentionSeconds = MinResultRetentionSeconds - 1 },
		"long retention":  func(c *wire.Capabilities) { c.ResultRetentionSeconds = MaxResultRetentionSeconds + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			if Capabilities(candidate) == nil {
				t.Fatal("invalid capabilities accepted")
			}
		})
	}
}

func TestRequestAndResponse(t *testing.T) {
	request := fixtureRequest(wire.Seal)
	request.SessionRef, request.Namespace, request.StateID = "session", "fixture", "state"
	request.Message = []byte{0, 255, 128}
	if err := Request(request); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*wire.Request){
		"wrong version":     func(r *wire.Request) { r.APIVersion++ },
		"invalid request":   func(r *wire.Request) { r.RequestID = "bad" },
		"uppercase request": func(r *wire.Request) { r.RequestID = strings.ToUpper(r.RequestID) },
		"missing scope":     func(r *wire.Request) { r.OperationScopeID = 0 },
		"missing session":   func(r *wire.Request) { r.SessionRef = "" },
		"missing namespace": func(r *wire.Request) { r.Namespace = "" },
		"unknown method":    func(r *wire.Request) { r.Method = "unknown" },
		"invalid JSON":      func(r *wire.Request) { r.ProviderJSON = json.RawMessage(`{`) },
		"message limit":     func(r *wire.Request) { r.Message = make([]byte, MaxMessageBytes+1) },
		"invalid scheme":    func(r *wire.Request) { r.Scheme = "bad:scheme" },
		"invalid UUID":      func(r *wire.Request) { r.NextUUID = "bad" },
		"long reference":    func(r *wire.Request) { r.StateID = strings.Repeat("s", maxReferenceBytes+1) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := request
			mutate(&candidate)
			if Request(candidate) == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
	prepare := fixtureRequest(wire.PrepareProfile)
	if Request(prepare) == nil {
		t.Fatal("prepare_profile without a scheme accepted")
	}
	begin := fixtureRequest(wire.BeginSession)
	begin.ProfileRef, begin.Message, begin.PayloadUUID = "profile", []byte{1}, uuid.NewString()
	if Request(begin) == nil {
		t.Fatal("begin_session without its next UUID accepted")
	}

	reply := wire.Response{APIVersion: 1, RequestID: request.RequestID, OperationScopeID: request.OperationScopeID, Success: true, AuthContext: request.AuthContext, Message: request.Message}
	if err := Response(reply, request); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*wire.Response){
		"response version": func(r *wire.Response) { r.APIVersion++ },
		"response request": func(r *wire.Response) { r.RequestID = uuid.NewString() },
		"response scope":   func(r *wire.Response) { r.OperationScopeID++ },
		"response auth":    func(r *wire.Response) { r.AuthContext = "different" },
		"contradiction":    func(r *wire.Response) { r.Error = &wire.Failure{Code: "failure"} },
		"failure shape":    func(r *wire.Response) { r.Success = false },
		"unknown outcome": func(r *wire.Response) {
			r.Success = false
			r.Error = &wire.Failure{Code: "failed", Outcome: "unknown-value"}
		},
		"response JSON":  func(r *wire.Response) { r.ProviderJSON = json.RawMessage(`{`) },
		"response limit": func(r *wire.Response) { r.AgentConfig = make([]byte, MaxMessageBytes+1) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := reply
			mutate(&candidate)
			if Response(candidate, request) == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
	failed := reply
	failed.Success = false
	var remote *wire.Failure
	for _, outcome := range []string{"", wire.OutcomeRejected, wire.OutcomeUnresolved} {
		failed.Error = &wire.Failure{Code: "session_unavailable", Outcome: outcome}
		if err := Response(failed, request); !errors.As(err, &remote) || remote.Code != "session_unavailable" || remote.Outcome != outcome {
			t.Fatalf("failure with outcome %q lost: %v", outcome, err)
		}
	}
	for _, method := range []string{wire.PrepareProfile, wire.BeginSession} {
		candidateRequest := fixtureRequest(method)
		candidateReply := wire.Response{APIVersion: 1, RequestID: candidateRequest.RequestID, OperationScopeID: candidateRequest.OperationScopeID, AuthContext: candidateRequest.AuthContext, Success: true}
		if Response(candidateReply, candidateRequest) == nil {
			t.Fatalf("missing %s result accepted", method)
		}
	}
	for _, method := range []string{wire.Open, wire.Seal} {
		request.Method = method
		request.ProfileRef = "profile"
		for _, mutate := range []func(*wire.Response){
			func(r *wire.Response) { r.ProfileRef = "wrong-profile" },
			func(r *wire.Response) { r.SessionRef = "wrong-session" },
			func(r *wire.Response) { r.Namespace = "wrong-namespace" },
			func(r *wire.Response) { r.StateID = "wrong-state" },
		} {
			candidate := reply
			mutate(&candidate)
			if Response(candidate, request) == nil {
				t.Fatalf("%s accepted a different session identity", method)
			}
		}
	}
}

func TestStorageRequests(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	if err := StateKey(wire.StateKey{Namespace: "ns", StateID: "bc/row:1"}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []wire.StateKey{{Namespace: "", StateID: "a"}, {Namespace: "ns", StateID: "bad id"}, {Namespace: "ns", StateID: strings.Repeat("a", MaxStateIDBytes+1)}} {
		if !errors.Is(StateKey(key), ErrInvalidInput) {
			t.Fatalf("key %+v accepted", key)
		}
	}
	lookup := wire.LookupResultRequest{StateKey: wire.StateKey{Namespace: "ns", StateID: "a"}, RequestID: "r", InputDigest: digest}
	if err := LookupResult(lookup); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*wire.LookupResultRequest){
		func(r *wire.LookupResultRequest) { r.RequestID = "" },
		func(r *wire.LookupResultRequest) { r.InputDigest = strings.ToUpper(digest) },
		func(r *wire.LookupResultRequest) { r.InputDigest = digest[:62] },
	} {
		candidate := lookup
		mutate(&candidate)
		if !errors.Is(LookupResult(candidate), ErrInvalidInput) {
			t.Fatalf("lookup %+v accepted", candidate)
		}
	}

	commit := wire.CommitRequest{Namespace: "ns", Expect: []wire.Expectation{{StateID: "a", Revision: 1}, {StateID: "b", Absent: true}},
		Writes: []wire.StateWrite{{StateID: "a", StateBlob: []byte{1}}, {StateID: "b", StateBlob: []byte{2}, ProviderJSON: json.RawMessage(`{"k":1}`)}},
		Result: &wire.ResultRecord{StateID: "a", RequestID: "r", InputDigest: digest, Result: json.RawMessage(`{}`)}}
	if err := Commit(commit); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*wire.CommitRequest){
		"empty":                func(r *wire.CommitRequest) { r.Writes, r.Result = nil, nil },
		"namespace":            func(r *wire.CommitRequest) { r.Namespace = "" },
		"both expectations":    func(r *wire.CommitRequest) { r.Expect = []wire.Expectation{{StateID: "a", Revision: 1, Absent: true}} },
		"neither expectation":  func(r *wire.CommitRequest) { r.Expect = []wire.Expectation{{StateID: "a"}} },
		"duplicate expect":     func(r *wire.CommitRequest) { r.Expect = append(r.Expect, wire.Expectation{StateID: "a", Revision: 2}) },
		"duplicate write":      func(r *wire.CommitRequest) { r.Writes = append(r.Writes, wire.StateWrite{StateID: "a"}) },
		"provider JSON array":  func(r *wire.CommitRequest) { r.Writes[0].ProviderJSON = json.RawMessage(`[]`) },
		"state blob limit":     func(r *wire.CommitRequest) { r.Writes[0].StateBlob = make([]byte, MaxStateBlobBytes+1) },
		"result without value": func(r *wire.CommitRequest) { r.Result.Result = nil },
		"result digest":        func(r *wire.CommitRequest) { r.Result.InputDigest = "x" },
		"too many rows": func(r *wire.CommitRequest) {
			r.Expect = nil
			r.Writes = nil
			for i := range MaxCommitRows + 1 {
				r.Writes = append(r.Writes, wire.StateWrite{StateID: "row" + strings.Repeat("x", i)})
			}
		},
		"write bytes": func(r *wire.CommitRequest) {
			r.Writes = nil
			for i := range MaxCommitWriteBytes/MaxStateBlobBytes + 1 {
				r.Writes = append(r.Writes, wire.StateWrite{StateID: "row" + strings.Repeat("x", i), StateBlob: make([]byte, MaxStateBlobBytes)})
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := commit
			candidate.Expect = append([]wire.Expectation(nil), commit.Expect...)
			candidate.Writes = append([]wire.StateWrite(nil), commit.Writes...)
			result := *commit.Result
			candidate.Result = &result
			mutate(&candidate)
			if !errors.Is(Commit(candidate), ErrInvalidInput) {
				t.Fatal("invalid commit accepted")
			}
		})
	}
	if normalized, err := NormalizeProviderJSON(nil, nil); err != nil || string(normalized) != "{}" {
		t.Fatalf("omitted provider JSON: %s %v", normalized, err)
	}
	if !errors.Is(&PreconditionError{StateID: "a"}, ErrPreconditionFailed) {
		t.Fatal("precondition error does not match its sentinel")
	}
}

func fixtureRequest(method string) wire.Request {
	return wire.Request{APIVersion: wire.APIVersion, RequestID: uuid.NewString(), OperationScopeID: 7, Method: method, AuthContext: "transient-context"}
}
