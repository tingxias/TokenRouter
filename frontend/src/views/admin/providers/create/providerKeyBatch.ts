// providerKeyBatch.ts parses named API Key pairs pasted as tab-separated rows.
// The parser leaves secret handling to the create dialog and returns no
// partially accepted values when any nonempty row is malformed.

// ProviderKeyBatchEntry pairs the provider name with its upstream API Key.
export interface ProviderKeyBatchEntry {
  name: string // Provider display name.
  apiKey: string // Upstream API Key.
}

// ProviderKeyBatchParseResult carries accepted rows or the first invalid line.
export interface ProviderKeyBatchParseResult {
  entries: ProviderKeyBatchEntry[] // Parsed provider entries.
  invalidLine: number | null // One-based malformed source line.
}

// parseProviderKeyBatch reads nonempty lines as name<TAB>API Key pairs.
export function parseProviderKeyBatch(source: string): ProviderKeyBatchParseResult {
  const entries: ProviderKeyBatchEntry[] = []
  const lines = source.split(/\r\n|\n|\r/)

  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index]!
    if (!line.trim()) continue
    const [name, apiKey, ...unexpected] = line.split('\t').map((field) => field.trim())
    if (!name || !apiKey || unexpected.length > 0) {
      return { entries: [], invalidLine: index + 1 }
    }
    entries.push({ name, apiKey })
  }

  return { entries, invalidLine: null }
}
