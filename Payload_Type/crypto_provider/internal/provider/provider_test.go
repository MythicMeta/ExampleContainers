package provider

import (
	"context"
	"slices"
	"testing"

	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/service"
	"github.com/MythicMeta/ExampleContainers/Payload_Type/crypto_provider/internal/wirecheck"
	wire "github.com/MythicMeta/MythicContainer/cryptoproviderstructs"
	"github.com/google/uuid"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	t.Setenv("RABBITMQ_URL", "amqp://test:password@127.0.0.1:5672/mythic_vhost")
	t.Setenv("EXAMPLE_CRYPTO_PROVIDER_NAME", "")
	t.Setenv("EXAMPLE_CRYPTO_RPC_TIMEOUT", "")
	config, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func testProvider(t *testing.T) service.Backend {
	t.Helper()
	// A volatile implementation need not use the optional durable state store.
	backend, err := New(testConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	return backend
}

func requestFor(method string) wire.Request {
	return wire.Request{
		APIVersion: wire.APIVersion, RequestID: uuid.NewString(), OperationScopeID: 7,
		Method: method, Scheme: "example", ProfileRef: "profile", SessionRef: "session",
		Namespace: "operation-7", StateID: "state", Message: []byte("initial-message"),
		PayloadUUID: uuid.NewString(), NextUUID: uuid.NewString(),
		AuthContext: "mctx_this-request-only",
	}
}

func assertIdentity(t *testing.T, request wire.Request, response wire.Response) {
	t.Helper()
	if response.APIVersion != wire.APIVersion || response.RequestID != request.RequestID || response.OperationScopeID != request.OperationScopeID || response.AuthContext != request.AuthContext {
		t.Fatal("provider lost API version, request identity, operation scope, or transient authorization")
	}
}

func TestRegisteredCapabilitiesAreValidAndVolatile(t *testing.T) {
	capabilities := testConfig(t).Service.Capabilities
	if err := wirecheck.Capabilities(capabilities); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(capabilities.Schemes, []string{"example"}) || capabilities.SessionPersistence != "volatile" {
		t.Fatalf("unexpected capabilities: %#v", capabilities)
	}
}

func TestNewRejectsInvalidCapabilities(t *testing.T) {
	config := testConfig(t)
	config.Service.Capabilities.Schemes = nil
	if _, err := New(config, nil); err == nil {
		t.Fatal("provider accepted capabilities without a scheme")
	}
}

func TestProtocolStubsRejectBeforeAnyCryptographicEffect(t *testing.T) {
	backend := testProvider(t)
	for _, method := range []string{wire.PrepareProfile, wire.BeginSession, wire.Open, wire.Seal} {
		t.Run(method, func(t *testing.T) {
			request := requestFor(method)
			if err := wirecheck.Request(request); err != nil {
				t.Fatal(err)
			}
			response := backend.Handle(context.Background(), request)
			assertIdentity(t, request, response)
			if response.Success || response.Error == nil || response.Error.Code != "not_implemented" || response.Error.Outcome != wire.OutcomeRejected {
				t.Fatalf("stub was accepted or reported an ambiguous effect: %#v", response)
			}
			if response.ProfileRef != "" || response.SessionRef != "" || len(response.Message) != 0 || len(response.AgentConfig) != 0 {
				t.Fatal("stub manufactured protocol output")
			}
		})
	}
}

func TestInvalidRequestsAreRejectedBeforeDispatch(t *testing.T) {
	backend := testProvider(t)
	for _, change := range []func(*wire.Request){
		func(r *wire.Request) { r.APIVersion++ },
		func(r *wire.Request) { r.RequestID = "invalid" },
		func(r *wire.Request) { r.OperationScopeID = 0 },
		func(r *wire.Request) { r.Method = "unknown" },
	} {
		request := requestFor(wire.PrepareProfile)
		change(&request)
		response := backend.Handle(context.Background(), request)
		assertIdentity(t, request, response)
		if response.Success || response.Error == nil || response.Error.Code != "invalid_input" || response.Error.Outcome != wire.OutcomeRejected {
			t.Fatalf("invalid input was accepted: %#v", response)
		}
	}
}
