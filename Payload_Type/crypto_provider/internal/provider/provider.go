// Package provider is the replaceable part of this example. Add your protocol,
// configuration and state management here; keep the Mythic adapter separate.
package provider

import (
	"context"

	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/service"
	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/storage"
	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/wirecheck"
	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
)

type Config struct {
	Service service.Config
}

func LoadConfig() (Config, error) {
	config, err := service.LoadConfig("example_crypto", "EXAMPLE_CRYPTO")
	if err != nil {
		return Config{}, err
	}
	config.Description = "Crypto provider skeleton; protocol methods are not implemented"
	config.Version = "0.0.1"
	config.Capabilities = wire.Capabilities{
		APIVersion: wire.APIVersion, Schemes: []string{"example"}, Establishment: "single_round",
		SessionPersistence: "volatile", MaxMessageBytes: 1 << 20, ResultRetentionSeconds: 300,
	}
	return Config{Service: config}, nil
}

type Provider struct{}

// New receives the client for Mythic's opaque state store. This skeleton does
// not use it: construction must not read or write state, because storage is
// authorized only by a request's context. A durable provider can retain the
// store and pass each request's context to its load, commit and get_result calls.
func New(config Config, _ storage.Store) (service.Backend, error) {
	if err := wirecheck.Capabilities(config.Service.Capabilities); err != nil {
		return nil, err
	}
	return &Provider{}, nil
}

func (p *Provider) Close() {}

func (p *Provider) Handle(_ context.Context, request wire.Request) wire.Response {
	response := wire.Response{
		APIVersion: wire.APIVersion, RequestID: request.RequestID,
		OperationScopeID: request.OperationScopeID, AuthContext: request.AuthContext,
	}
	if err := wirecheck.Request(request); err != nil {
		response.Error = &wire.Failure{Code: "invalid_input", Message: err.Error(), Outcome: wire.OutcomeRejected}
		return response
	}
	// A durable implementation of every method first calls get_result with the
	// request ID and its own digest of the request (excluding auth_context). It
	// returns a saved result unchanged and fails a reused ID with other input.
	switch request.Method {
	case wire.PrepareProfile:
		// TODO: Validate scheme and provider_json. Return profile_ref and opaque
		// agent_config, and bind the profile to operation_scope_id. Return the
		// namespace and state_id that later requests for this profile should carry.
	case wire.BeginSession:
		// TODO: Authenticate the initial message and the payload_uuid/next_uuid
		// claims against this operation's profile. Return session_ref, namespace,
		// optional state_id, and the nonempty establishment reply in message.
		// The reply must give the agent next_uuid. Commit the session's state and
		// the exact result together before returning.
	case wire.Open:
		// TODO: Verify that the session belongs to this operation, then open the
		// authenticated packet and return plaintext in message. Commit the state
		// change and the result together, so a retry does not advance receive
		// state twice. Reject an oversized or unauthentic packet as rejected.
	case wire.Seal:
		// TODO: Verify that the session belongs to this operation, then seal and
		// return ciphertext in message. Commit the state change and the result
		// together; a repeated request_id must return the same bytes without
		// encrypting again. Keep the session usable if a sealed reply is never
		// delivered.
	}
	// Every unfinished method rejects before changing any cryptographic state.
	response.Error = &wire.Failure{
		Code: "not_implemented", Message: "implement this protocol method in internal/provider",
		Outcome: wire.OutcomeRejected,
	}
	return response
}
