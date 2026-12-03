import { describe, expect, it } from 'vitest'
import { buildMagpieImportLink } from '../magpieImport'

// magpieImport.spec.ts checks the URL handed to Magpie using synthetic credentials
// and gateway addresses. These cases cover endpoint projection, stable provider
// identity, and failure paths that must produce an error instead of a dispatchable URL.

// importInput supplies distinct console and gateway addresses, a key, and a group
// whose admitted protocols can be overridden independently by each case.
const importInput = {
  dashboardOrigin: 'https://console.example',
  baseUrl: ' https://api.example/relay/v1beta/ ',
  siteName: '站点',
  row: { id: 21, group_id: 7, name: '开发 & QA', key: 'test-credential+&=#' },
  group: {
    allowed_protocols: [
      'openai_chat_completions',
      'openai_responses',
      'anthropic_messages',
      'gemini_generate_content',
      'openai_embeddings',
    ],
    claude_code_only: false,
  },
} satisfies Parameters<typeof buildMagpieImportLink>[0]

// importParameters returns the query recognized by the desktop importer.
// The helper rejects unsuccessful inputs and asserts the fixed scheme and action
// so later tests can focus on decoded parameter values.
function importParameters(input: Parameters<typeof buildMagpieImportLink>[0]): URLSearchParams {
  const result = buildMagpieImportLink(input)
  if ('error' in result) throw new Error(result.error)
  const url = new URL(result.url)
  expect(url.protocol).toBe('magpie:')
  expect(url.host).toBe('import')
  return url.searchParams
}

describe('Magpie key import', () => {
  // The group admits four supported text protocols plus embeddings, with a
  // versioned gateway behind a proxy. Magpie receives exactly its supported fields.
  it('encodes the key and maps supported protocols to the correct base URLs', () => {
    const query = importParameters(importInput)
    expect(Object.fromEntries(query)).toEqual({
      name: '开发 & QA · 站点',
      id: expect.stringMatching(/^tokenrouter-[a-f0-9]{16}-21$/),
      key: importInput.row.key,
      chat: 'https://api.example/relay/v1',
      responses: 'https://api.example/relay/v1',
      anthropic: 'https://api.example/relay',
      gemini: 'https://api.example/relay/v1beta',
    })
  })

  // A renamed or rotated key still identifies its existing desktop provider.
  // Another key or TokenRouter instance must produce a separate provider identity.
  it('keeps the desktop provider ID stable across renames and key rotation', () => {
    const id = importParameters(importInput).get('id')
    const changedRow = { ...importInput.row, name: '新名称', key: 'test-credential-rotated' }
    expect(
      importParameters({ ...importInput, row: changedRow, siteName: '新站点' }).get('id'),
    ).toBe(id)
    expect(importParameters({ ...importInput, row: { ...changedRow, id: 22 } }).get('id')).not.toBe(
      id,
    )
    expect(
      importParameters({ ...importInput, baseUrl: 'https://api.example/other' }).get('id'),
    ).not.toBe(id)
    expect(
      importParameters({ ...importInput, dashboardOrigin: 'https://other.example' }).get('id'),
    ).not.toBe(id)
  })

  // Blank optional settings use the current console address and TokenRouter
  // branding. Local HTTP remains usable because Magpie accepts private-network endpoints.
  it.each([
    'http://localhost:5173',
    'http://127.0.0.1',
    'http://10.0.0.1',
    'http://172.31.0.1',
    'http://192.168.1.1',
    'http://gateway.local',
    'http://[::1]',
    'http://[fd12:3456::1]',
    'http://[::ffff:c0a8:64]',
  ])('accepts the local console origin %s with blank settings', (dashboardOrigin) => {
    const query = importParameters({
      ...importInput,
      dashboardOrigin,
      baseUrl: ' ',
      siteName: ' ',
      row: { ...importInput.row, name: '' },
    })
    expect(query.get('name')).toBe('TokenRouter')
    expect(query.get('responses')).toBe(`${dashboardOrigin}/v1`)
  })

  // Unsupported, ambiguous, or public plaintext URLs must be rejected during
  // link construction. A configured invalid address must never silently select the console.
  it.each([
    'http://api.example',
    'http://172.32.0.1',
    'http://[fe80::1]',
    'https://operator@api.example',
    'https://@api.example',
    'https://api.example/relay?',
    'https://api.example/relay#',
    'https://api.example/relay/%',
    'https:///api.example',
    'https://api.example\\relay',
    '//api.example',
    'magpie://import',
  ])('rejects invalid configured endpoint %s', (baseUrl) => {
    expect(buildMagpieImportLink({ ...importInput, baseUrl })).toEqual({ error: 'invalidBase' })
  })

  // The desktop parser limits secret size and rejects control bytes. Empty secrets
  // also fail here because this action must import the selected row's credential.
  it.each(['', '  ', ' test\n', '界'.repeat(1366)])(
    'rejects invalid selected credentials',
    (key) => {
      expect(buildMagpieImportLink({ ...importInput, row: { ...importInput.row, key } })).toEqual({
        error: 'invalidKey',
      })
    },
  )

  // These rows cannot supply a single group that Magpie can use. A generic provider
  // must not be generated for missing, composite, restricted, or nontext routing.
  it('rejects rows without a compatible single group', () => {
    const inputs: Array<Parameters<typeof buildMagpieImportLink>[0]> = [
      { ...importInput, row: { ...importInput.row, group_id: null } },
      { ...importInput, row: { ...importInput.row, is_composite: true } },
      { ...importInput, group: undefined },
      { ...importInput, group: { ...importInput.group, claude_code_only: true } },
      { ...importInput, group: { ...importInput.group, allowed_protocols: ['openai_embeddings'] } },
    ]
    for (const input of inputs) {
      expect(buildMagpieImportLink(input)).toEqual({ error: 'unsupportedGroup' })
    }
  })
})
