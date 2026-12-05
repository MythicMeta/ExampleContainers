// Package wirecheck holds the provider's own checks and limits for the
// messages of Mythic's crypto provider API. The SDK declares only the message
// types. These rules follow Mythic's crypto/provider README; Mythic still
// validates every message itself.
package wirecheck

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"

	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
	"github.com/google/uuid"
)

const (
	// MaxMessageBytes bounds a request's message and provider JSON, and a
	// response's message, agent config and provider JSON.
	MaxMessageBytes = 64 << 20
	// MinResultRetentionSeconds is the shortest retention Mythic accepts. While
	// a callback exchange is live Mythic may repeat its provider requests, so
	// their saved results must outlive the exchange's 300-second lease.
	MinResultRetentionSeconds = 300
	// MaxResultRetentionSeconds is the longest retention Mythic accepts: its
	// retention job reads the advertised value as a 32-bit integer.
	MaxResultRetentionSeconds = math.MaxInt32
	// maxReferenceBytes bounds each profile, session, namespace and state
	// reference in a request or response.
	maxReferenceBytes = 1024
	maxSchemes        = 128
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// Name checks a provider's registered name, which is also part of its routing
// key.
func Name(name string) error {
	if !identifier.MatchString(name) {
		return errors.New("invalid crypto provider name")
	}
	return nil
}

// Capabilities checks the capabilities a provider advertises.
func Capabilities(c wire.Capabilities) error {
	if c.APIVersion != wire.APIVersion || c.Establishment != "single_round" {
		return errors.New("unsupported crypto provider API or establishment mode")
	}
	if c.SessionPersistence != "durable" && c.SessionPersistence != "volatile" {
		return errors.New("invalid crypto provider persistence mode")
	}
	if len(c.Schemes) == 0 || len(c.Schemes) > maxSchemes || c.MaxMessageBytes < 1 || c.MaxMessageBytes > MaxMessageBytes ||
		c.ResultRetentionSeconds < MinResultRetentionSeconds || c.ResultRetentionSeconds > MaxResultRetentionSeconds {
		return errors.New("invalid crypto provider capabilities")
	}
	seen := map[string]bool{}
	for _, scheme := range c.Schemes {
		if !identifier.MatchString(scheme) || seen[scheme] {
			return errors.New("invalid or duplicate crypto scheme")
		}
		seen[scheme] = true
	}
	return nil
}

// Request checks one request from Mythic.
func Request(r wire.Request) error {
	if r.APIVersion != wire.APIVersion {
		return errors.New("unsupported crypto provider API version")
	}
	if !canonicalUUID(r.RequestID) {
		return errors.New("invalid crypto request ID")
	}
	if r.OperationScopeID <= 0 {
		return errors.New("crypto operation scope is required")
	}
	if len(r.Message) > MaxMessageBytes || len(r.ProviderJSON) > MaxMessageBytes {
		return errors.New("crypto provider request exceeds limit")
	}
	if len(r.ProviderJSON) > 0 && !json.Valid(r.ProviderJSON) {
		return errors.New("invalid provider JSON")
	}
	if r.Scheme != "" && !identifier.MatchString(r.Scheme) {
		return errors.New("invalid crypto scheme")
	}
	for _, value := range []string{r.PayloadUUID, r.NextUUID} {
		if value != "" && !canonicalUUID(value) {
			return errors.New("invalid crypto request UUID")
		}
	}
	switch r.Method {
	case wire.PrepareProfile:
		if r.Scheme == "" {
			return errors.New("crypto scheme is required")
		}
	case wire.BeginSession:
		if r.ProfileRef == "" || len(r.Message) == 0 {
			return errors.New("profile and initial message are required")
		}
		if r.PayloadUUID == "" || r.NextUUID == "" {
			return errors.New("crypto routing claims are required")
		}
	case wire.Open, wire.Seal:
		if r.SessionRef == "" || r.Namespace == "" {
			return errors.New("crypto session and namespace are required")
		}
	default:
		return errors.New("unknown crypto provider method")
	}
	if !referencesFit(r.ProfileRef, r.SessionRef, r.Namespace, r.StateID) {
		return errors.New("crypto reference exceeds limit")
	}
	return nil
}

// Response checks that r can answer request as Mythic requires. For a failed
// response that is well formed it returns r.Error.
func Response(r wire.Response, request wire.Request) error {
	if r.APIVersion != wire.APIVersion || r.RequestID != request.RequestID || r.OperationScopeID != request.OperationScopeID || r.AuthContext != request.AuthContext {
		return errors.New("mismatched crypto provider response")
	}
	if !r.Success {
		if r.Error == nil || r.Error.Code == "" {
			return errors.New("invalid crypto provider failure")
		}
		if r.Error.Outcome != "" && r.Error.Outcome != wire.OutcomeRejected && r.Error.Outcome != wire.OutcomeUnresolved {
			return errors.New("invalid crypto provider failure outcome")
		}
		return r.Error
	}
	if r.Error != nil {
		return errors.New("contradictory crypto provider response")
	}
	if len(r.Message) > MaxMessageBytes || len(r.AgentConfig) > MaxMessageBytes || len(r.ProviderJSON) > MaxMessageBytes {
		return errors.New("crypto provider response exceeds limit")
	}
	if len(r.ProviderJSON) > 0 && !json.Valid(r.ProviderJSON) {
		return errors.New("invalid provider response JSON")
	}
	if !referencesFit(r.ProfileRef, r.SessionRef, r.Namespace, r.StateID) {
		return errors.New("crypto response reference exceeds limit")
	}
	switch request.Method {
	case wire.PrepareProfile:
		if r.ProfileRef == "" {
			return errors.New("provider omitted profile reference")
		}
	case wire.BeginSession:
		if r.SessionRef == "" || r.Namespace == "" || len(r.Message) == 0 {
			return errors.New("provider omitted established session or reply")
		}
	case wire.Open, wire.Seal:
		for _, identity := range [][2]string{
			{r.ProfileRef, request.ProfileRef},
			{r.SessionRef, request.SessionRef},
			{r.Namespace, request.Namespace},
			{r.StateID, request.StateID},
		} {
			if identity[0] != "" && identity[0] != identity[1] {
				return errors.New("mismatched crypto provider session")
			}
		}
	}
	return nil
}

func canonicalUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.String() == value
}

func referencesFit(values ...string) bool {
	for _, value := range values {
		if len(value) > maxReferenceBytes {
			return false
		}
	}
	return true
}
