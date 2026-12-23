package capability

import "github.com/TokenFlux/TokenRouter/internal/protocol"

const (
	ProtocolAnthropicMessages     = protocol.ProtocolAnthropicMessages
	ProtocolGeminiGenerateContent = protocol.ProtocolGeminiGenerateContent
	ProtocolOpenAIChatCompletions = protocol.ProtocolOpenAIChatCompletions
	ProtocolOpenAIResponses       = protocol.ProtocolOpenAIResponses
	ProtocolSeedanceTasks         = protocol.ProtocolSeedanceTasks
)

// legacy_protocol_aliases.go preserves the former capability-package names
// for protocol identifiers used by integrations while protocol owns the
// canonical persisted identifier type and constants.

// ProtocolID keeps source compatibility for callers that previously used the
// protocol identifier type through the capability package.
type ProtocolID = protocol.ProtocolID
