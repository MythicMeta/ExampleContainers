package wirecheck

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
)

// Storage outcomes that prove nothing was applied, one per storage failure
// code.
var (
	ErrInvalidInput       = errors.New("invalid crypto provider state request")
	ErrNotFound           = errors.New("crypto provider state or result not found")
	ErrPreconditionFailed = errors.New("crypto provider state does not match the commit's expectation")
	ErrRequestConflict    = errors.New("crypto provider request ID has a different input digest")
)

// PreconditionError names the row whose expectation failed. errors.Is matches
// it to ErrPreconditionFailed.
type PreconditionError struct {
	StateID string
}

func (e *PreconditionError) Error() string {
	return fmt.Sprintf("crypto provider state %q does not match the commit's expectation", e.StateID)
}

func (e *PreconditionError) Is(target error) bool { return target == ErrPreconditionFailed }

// Limits of Mythic's storage route.
const (
	MaxNamespaceBytes    = 128
	MaxStateIDBytes      = 256
	MaxRequestIDBytes    = 128
	MaxStateBlobBytes    = 16 << 20
	MaxProviderJSONBytes = 1 << 20
	// MaxResultBytes bounds one saved result.
	MaxResultBytes = 64 << 20
	// MaxCommitRows bounds the distinct state IDs one commit names across its
	// expectations, writes and result.
	MaxCommitRows = 64
	// MaxCommitWriteBytes bounds the state_blob and provider_json bytes of all
	// writes in one commit.
	MaxCommitWriteBytes = 32 << 20
)

// StateKey checks a row key.
func StateKey(k wire.StateKey) error {
	if !validIdentifier(k.Namespace, MaxNamespaceBytes) || !validIdentifier(k.StateID, MaxStateIDBytes) {
		return ErrInvalidInput
	}
	return nil
}

// LookupResult checks a get_result request.
func LookupResult(r wire.LookupResultRequest) error {
	if err := StateKey(r.StateKey); err != nil {
		return err
	}
	if !validIdentifier(r.RequestID, MaxRequestIDBytes) || !validDigest(r.InputDigest) {
		return ErrInvalidInput
	}
	return nil
}

// Commit checks every rule and limit of a commit that does not depend on
// stored rows.
func Commit(r wire.CommitRequest) error {
	if !validIdentifier(r.Namespace, MaxNamespaceBytes) || len(r.Writes) == 0 && r.Result == nil {
		return ErrInvalidInput
	}
	rows := make(map[string]struct{})
	name := func(stateID string) error {
		if !validIdentifier(stateID, MaxStateIDBytes) {
			return ErrInvalidInput
		}
		rows[stateID] = struct{}{}
		if len(rows) > MaxCommitRows {
			return ErrInvalidInput
		}
		return nil
	}
	expected := make(map[string]struct{}, len(r.Expect))
	for _, e := range r.Expect {
		if err := name(e.StateID); err != nil {
			return err
		}
		if _, duplicate := expected[e.StateID]; duplicate || e.Absent == (e.Revision != 0) || e.Revision < 0 {
			return ErrInvalidInput
		}
		expected[e.StateID] = struct{}{}
	}
	written := make(map[string]struct{}, len(r.Writes))
	total := 0
	for _, w := range r.Writes {
		if err := name(w.StateID); err != nil {
			return err
		}
		if _, duplicate := written[w.StateID]; duplicate {
			return ErrInvalidInput
		}
		written[w.StateID] = struct{}{}
		if _, err := NormalizeProviderJSON(w.StateBlob, w.ProviderJSON); err != nil {
			return err
		}
		total += len(w.StateBlob) + len(w.ProviderJSON)
		if total > MaxCommitWriteBytes {
			return ErrInvalidInput
		}
	}
	if r.Result != nil {
		if err := name(r.Result.StateID); err != nil {
			return err
		}
		lookup := wire.LookupResultRequest{StateKey: wire.StateKey{Namespace: r.Namespace, StateID: r.Result.StateID}, RequestID: r.Result.RequestID, InputDigest: r.Result.InputDigest}
		if err := LookupResult(lookup); err != nil {
			return err
		}
		if len(r.Result.Result) == 0 || len(r.Result.Result) > MaxResultBytes || !json.Valid(r.Result.Result) {
			return ErrInvalidInput
		}
	}
	return nil
}

// NormalizeProviderJSON checks one row's limits and returns its provider JSON,
// with {} for an omitted value, as Mythic stores it.
func NormalizeProviderJSON(blob []byte, providerJSON json.RawMessage) (json.RawMessage, error) {
	if len(blob) > MaxStateBlobBytes || len(providerJSON) > MaxProviderJSONBytes {
		return nil, ErrInvalidInput
	}
	if len(providerJSON) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(providerJSON) || strings.TrimSpace(string(providerJSON))[0] != '{' {
		return nil, ErrInvalidInput
	}
	return providerJSON, nil
}

func validIdentifier(value string, limit int) bool {
	if value == "" || len(value) > limit {
		return false
	}
	for _, c := range value {
		if !identifierRune(c) {
			return false
		}
	}
	return true
}

func identifierRune(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._:/-", c)
}

func validDigest(digest string) bool {
	if len(digest) != 64 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
