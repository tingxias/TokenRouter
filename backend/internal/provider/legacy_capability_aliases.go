package provider

import "github.com/TokenFlux/TokenRouter/internal/routing/capability"

// legacy_capability_aliases.go preserves provider-package names for platform
// and authentication identifiers that now have their canonical definitions in
// routing/capability.

const (
	PlatformAnthropic   = capability.PlatformAnthropic
	PlatformOpenAI      = capability.PlatformOpenAI
	PlatformGemini      = capability.PlatformGemini
	PlatformAntigravity = capability.PlatformAntigravity
	PlatformGrok        = capability.PlatformGrok
	PlatformQoder       = capability.PlatformQoder
	PlatformKimi        = capability.PlatformKimi
	PlatformZhipu       = capability.PlatformZhipu
	PlatformDeepseek    = capability.PlatformDeepseek
	PlatformMinimax     = capability.PlatformMinimax
	PlatformJev         = capability.PlatformJev
	PlatformOpenCode    = capability.PlatformOpenCode

	ProviderTypeOAuth          = capability.ProviderTypeOAuth
	ProviderTypeSetupToken     = capability.ProviderTypeSetupToken
	ProviderTypeAPIKey         = capability.ProviderTypeAPIKey
	ProviderTypeUpstream       = capability.ProviderTypeUpstream
	ProviderTypeBedrock        = capability.ProviderTypeBedrock
	ProviderTypeServiceAccount = capability.ProviderTypeServiceAccount
	ProviderTypeCosy           = capability.ProviderTypeCosy
)
