import type { Group } from '@/api/groups.types'
import type { ApiKey } from '@/api/keys.types'
import type { ProtocolID } from '@/api/protocols.types'

// magpieImport.ts produces the desktop import link for one selected API key.
// The gateway group supplies the permitted protocols, and Magpie's parser
// supplies the URL, endpoint, and credential rules for the handoff.

// MagpieImportInput holds the selected key, its group, and the site's routing settings.
interface MagpieImportInput {
  row: Pick<ApiKey, 'id' | 'name' | 'key' | 'group_id' | 'is_composite'> // Selected API key record.
  group?: Pick<Group, 'allowed_protocols' | 'claude_code_only'> // Effective bound group settings.
  dashboardOrigin: string // Current console origin.
  // baseUrl overrides the console origin when the operator configures a nonblank gateway address.
  baseUrl?: string
  siteName?: string // Configured site name.
}

// MagpieImportResult supplies an import URL or a localized error suffix for the page.
type MagpieImportResult =
  | { url: string } // Secret-bearing app URL.
  | { error: 'unsupportedGroup' | 'invalidBase' | 'invalidKey' } // User-facing failure reason.

// magpieEndpoints maps admitted gateway protocols to the separate endpoint parameters
// and version suffixes recognized by the Magpie importer.
const magpieEndpoints = [
  { protocol: 'openai_chat_completions', parameter: 'chat', suffix: '/v1' },
  { protocol: 'openai_responses', parameter: 'responses', suffix: '/v1' },
  { protocol: 'anthropic_messages', parameter: 'anthropic', suffix: '' },
  { protocol: 'gemini_generate_content', parameter: 'gemini', suffix: '/v1beta' },
] as const satisfies ReadonlyArray<{ protocol: ProtocolID; parameter: string; suffix: string }>

// permitsPlainHttp matches Magpie's loopback and private-network exception for
// normalized URL hostnames. Callers pass the parsed hostname so IPv4 aliases
// and IPv6 literals use the canonical browser form.
function permitsPlainHttp(hostname: string): boolean {
  if (
    hostname === 'localhost' ||
    hostname.endsWith('.local') ||
    hostname === '[::1]' ||
    /^\[f[cd][a-f0-9]{2}:/.test(hostname)
  ) {
    return true
  }

  // Go treats IPv4-mapped IPv6 addresses as IPv4 when checking the loopback
  // and private ranges, so decode the first two octets before applying those checks.
  const mapped = /^\[::ffff:([a-f0-9]+):[a-f0-9]+\]$/.exec(hostname)
  if (!mapped && !/^\d+\.\d+\.\d+\.\d+$/.test(hostname)) return false
  const firstWord = mapped ? parseInt(mapped[1], 16) : 0
  const [a, b] = mapped ? [firstWord >> 8, firstWord & 255] : hostname.split('.').map(Number)
  return a === 127 || a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168)
}

// normalizeGatewayRoot returns an HTTP(S) base that Magpie can accept, with
// any reverse-proxy prefix retained. It returns undefined when the address
// is malformed or uses insecure transport on a public host.
function normalizeGatewayRoot(value: string): string | undefined {
  // Inspect the original authority and separators because the browser URL parser removes
  // empty credentials and omits lone query or fragment delimiters from its properties.
  const authority = /^https?:\/\/([^/]+)/i.exec(value)?.[1]
  if (!authority || authority.includes('@') || /[?#\\\s]/.test(value)) return

  try {
    const url = new URL(value)
    if (url.protocol === 'http:' && !permitsPlainHttp(url.hostname)) return
    // The browser preserves malformed path escapes that Magpie's Go URL parser rejects.
    if (/%(?![a-f0-9]{2})/i.test(url.pathname)) return
    // Each protocol adds its own suffix, so strip an existing version suffix once
    // and keep the path prefix shared by endpoints served behind a reverse proxy.
    const path = url.pathname.replace(/\/+$/, '').replace(/\/v1(?:beta)?$/, '')
    return `${url.origin}${path}`
  } catch {
    return undefined
  }
}

// instanceId fingerprints two public addresses for the desktop provider ID.
// The synchronous FNV-1a calculation keeps link construction inside the click
// handler while remaining independent of the user's key secret and display name.
function instanceId(dashboardOrigin: string, gatewayRoot: string): string {
  let hash = 0xcbf29ce484222325n
  for (const byte of new TextEncoder().encode(JSON.stringify([dashboardOrigin, gatewayRoot]))) {
    hash = BigInt.asUintN(64, (hash ^ BigInt(byte)) * 0x100000001b3n)
  }
  return hash.toString(16).padStart(16, '0')
}

// buildMagpieImportLink returns a one-key desktop import URL for a compatible
// single-group key. The caller dispatches it directly from the user's action
// and keeps it out of rendered links, logs, and analytics because it contains the secret.
// @project-doc docs/interfaces/model_catalog_and_marketplace.md#magpie_key_import
export function buildMagpieImportLink(input: MagpieImportInput): MagpieImportResult {
  const { row, group, dashboardOrigin } = input
  if (row.is_composite || row.group_id == null || !group || group.claude_code_only) {
    return { error: 'unsupportedGroup' }
  }

  const endpoints = magpieEndpoints.filter(({ protocol }) =>
    group.allowed_protocols?.includes(protocol),
  )
  if (!endpoints.length) return { error: 'unsupportedGroup' }

  const gatewayRoot = normalizeGatewayRoot(input.baseUrl?.trim() || dashboardOrigin)
  if (!gatewayRoot) return { error: 'invalidBase' }

  // Validate the raw secret for control characters before trimming. The byte
  // limit matches Magpie's Go parser even when a key contains multibyte text.
  const key = row.key.trim()
  if (
    !key ||
    [...row.key].some(
      (character) => character.charCodeAt(0) < 32 || character.charCodeAt(0) === 127,
    ) ||
    new TextEncoder().encode(key).length > 4096
  ) {
    return { error: 'invalidKey' }
  }

  const site = input.siteName?.trim() || 'TokenRouter'
  const keyName = row.name.trim()
  const parameters = new URLSearchParams({
    name: keyName ? `${keyName} · ${site}` : site,
    id: `tokenrouter-${instanceId(dashboardOrigin, gatewayRoot)}-${row.id}`,
    key,
  })
  for (const { parameter, suffix } of endpoints) {
    parameters.set(parameter, `${gatewayRoot}${suffix}`)
  }
  return { url: `magpie://import?${parameters}` }
}
