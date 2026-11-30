import { beforeEach, describe, expect, it, vi } from 'vitest'

// { put } captures the frontend API request so tests can verify its JSON payload.
const { put } = vi.hoisted(() => ({
  put: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: { put },
  buildGatewayUrl: vi.fn(),
}))

import { updateFeishuNotificationConfig } from '@/api/admin/ops'

// admin.ops.feishu.spec.ts verifies Feishu notification request serialization at
// the frontend API boundary. Its fixtures model response-only credential flags
// that strict backend JSON decoding rejects at the server boundary before
// Feishu settings are persisted.

describe('admin ops Feishu API', () => {
  beforeEach(() => {
    put.mockReset()
    put.mockResolvedValue({ data: {} })
  })

  // Response-only presence flags may accompany editable values from the dialog.
  // The API request must omit them to satisfy the backend's strict update contract.
  it('sends only fields accepted by the Feishu settings update endpoint', async () => {
    const config = {
      enabled: true,
      min_severity: 'warning',
      webhook_url: 'https://open.feishu.cn/open-apis/bot/v2/hook/test',
      sign_secret: '',
      clear_webhook: false,
      clear_sign_secret: false,
      webhook_configured: true,
      sign_secret_configured: false,
    } as const

    await updateFeishuNotificationConfig(config)

    expect(put).toHaveBeenCalledWith('/admin/ops/feishu-notification/config', {
      enabled: true,
      min_severity: 'warning',
      webhook_url: 'https://open.feishu.cn/open-apis/bot/v2/hook/test',
      sign_secret: '',
      clear_webhook: false,
      clear_sign_secret: false,
    })
  })
})
