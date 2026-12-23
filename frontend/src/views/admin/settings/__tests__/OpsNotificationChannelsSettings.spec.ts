import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

import {
  createSettingsSaveRegistry,
  settingsSaveRegistryKey,
} from '@/composables/useSettingsSaveRegistry'
import OpsNotificationChannelsSettings from '../OpsNotificationChannelsSettings.vue'

/**
 * OpsNotificationChannelsSettings.spec.ts verifies the System Settings route editor uses the existing operations notification API.
 * The cases protect saved Feishu secret redaction, route persistence, and diagnostics through saved channels only.
 */

// Hoisted API and store spies expose channel persistence and localized feedback to the mounted editor.
const { getConfig, updateConfig, testChannel, showError, showSuccess } = vi.hoisted(() => ({
  getConfig: vi.fn(),
  updateConfig: vi.fn(),
  testChannel: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    getOpsNotificationCenterConfig: getConfig,
    updateOpsNotificationCenterConfig: updateConfig,
    testOpsNotificationChannel: testChannel,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showSuccess }),
}))

const savedFeishuChannel = {
  id: 'feishu-ops',
  name: '运维群',
  type: 'feishu' as const,
  enabled: true,
  events: ['ops.alert' as const, 'ops.report' as const],
  min_severity: 'warning' as const,
  webhook_configured: true,
  sign_secret_configured: true,
}

beforeEach(() => {
  vi.clearAllMocks()
  getConfig.mockResolvedValue({ channels: [savedFeishuChannel] })
  updateConfig.mockResolvedValue({ channels: [savedFeishuChannel] })
  testChannel.mockResolvedValue(undefined)
})

function mountWithSaveRegistry(active = true) {
  const saveRegistry = createSettingsSaveRegistry()
  const i18n = createI18n({
    legacy: false,
    locale: 'zh-CN',
    messages: {},
    missingWarn: false,
    fallbackWarn: false,
  })
  const wrapper = mount(OpsNotificationChannelsSettings, {
    props: { active },
    global: {
      plugins: [i18n],
      provide: { [settingsSaveRegistryKey as symbol]: saveRegistry.registry },
    },
  })
  return { wrapper, saveRegistry }
}

// This case loads an existing Feishu route without exposing its credentials.
// Page-level saving preserves the sanitized route, and diagnostics use its stable saved identity.
describe('运维通知渠道设置', () => {
  // The saved Feishu route starts with both credential-presence flags set.
  // Local changes use the shared settings registry while tests target its stable saved identity.
  it('keeps saved Feishu credentials hidden while saving and testing the configured channel', async () => {
    const { wrapper, saveRegistry } = mountWithSaveRegistry()
    await flushPromises()

    expect(getConfig).toHaveBeenCalledOnce()
    expect(wrapper.findAll('[data-testid^="notification-channel-"]')).toHaveLength(2)
    expect(wrapper.findAll('fieldset input[type="checkbox"]')).toHaveLength(5)
    expect(wrapper.text()).toContain('admin.ops.settings.channels.events.paymentLifecycle')
    expect(wrapper.findAll('input[aria-label="admin.ops.settings.channels.name"]')).toHaveLength(0)
    expect(wrapper.get('[data-testid="notification-channel-feishu"]').text()).toContain(
      'admin.ops.settings.channels.feishuDefault',
    )
    expect(wrapper.get('input[type="url"]').element).toHaveProperty('value', '')
    expect(wrapper.findAll('input[autocomplete="off"]')[1].element).toHaveProperty('value', '')

    const paymentEventOption = wrapper
      .findAll('fieldset label')
      .find((label) => label.text().includes('admin.ops.settings.channels.events.paymentLifecycle'))
    expect(paymentEventOption).toBeDefined()
    await paymentEventOption!.get('input').setValue(true)

    await wrapper
      .get('[data-testid="notification-channel-email"] textarea')
      .setValue('ops@example.com')
    expect(saveRegistry.dirty.value).toBe(true)

    await expect(saveRegistry.saveDirty()).resolves.toBe(true)
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith({
      channels: expect.arrayContaining([
        expect.objectContaining({
          id: 'ops-email',
          type: 'email',
          enabled: false,
          events: ['ops.alert', 'ops.report', 'payment.lifecycle'],
          recipients: ['ops@example.com'],
          min_severity: 'warning',
        }),
        expect.objectContaining({
          id: 'feishu-ops',
          name: 'admin.ops.settings.channels.feishuDefault',
          type: 'feishu',
          enabled: true,
          events: ['ops.alert', 'ops.report', 'payment.lifecycle'],
          recipients: [],
          min_severity: 'warning',
          rate_limit_per_hour: 0,
          webhook_url: '',
          sign_secret: '',
          clear_webhook: false,
          clear_sign_secret: false,
        }),
      ]),
    })
    expect(saveRegistry.dirty.value).toBe(false)

    await wrapper
      .get('[data-testid="notification-channel-feishu"]')
      .find('button.btn-secondary')
      .trigger('click')
    await flushPromises()

    expect(testChannel).toHaveBeenCalledWith('feishu-ops')
    expect(showSuccess).toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  // This case keeps background settings idle until the administrator opens their tab.
  // Opening the new tab loads channels once while preserving normal settings-page navigation behavior.
  it('loads notification channels only after the System Settings tab becomes active', async () => {
    const { wrapper } = mountWithSaveRegistry(false)
    await flushPromises()
    expect(getConfig).not.toHaveBeenCalled()

    await wrapper.setProps({ active: true })
    await flushPromises()
    expect(getConfig).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  // Duplicate email and Feishu records are normalized into the two fixed channel slots.
  // Saving preserves combined recipients and the active channel configuration.
  it('merges duplicate email routes and keeps one configured Feishu route', async () => {
    getConfig.mockResolvedValueOnce({
      channels: [
        {
          id: 'email-alerts',
          name: '告警邮件',
          type: 'email',
          enabled: true,
          events: ['ops.alert'],
          recipients: ['ops@example.com'],
          min_severity: 'critical',
          rate_limit_per_hour: 2,
          webhook_configured: false,
          sign_secret_configured: false,
        },
        {
          id: 'email-reports',
          name: '报告邮件',
          type: 'email',
          enabled: false,
          events: ['ops.report'],
          recipients: ['reports@example.com', 'OPS@example.com'],
          min_severity: 'warning',
          rate_limit_per_hour: 3,
          webhook_configured: false,
          sign_secret_configured: false,
        },
        {
          id: 'feishu-old',
          name: '旧飞书群',
          type: 'feishu',
          enabled: false,
          events: ['ops.report'],
          recipients: [],
          min_severity: '',
          rate_limit_per_hour: 0,
          webhook_configured: false,
          sign_secret_configured: false,
        },
        {
          ...savedFeishuChannel,
          id: 'feishu-current',
          name: '当前飞书群',
          enabled: true,
        },
      ],
    })
    updateConfig.mockResolvedValueOnce({ channels: [] })
    const { wrapper, saveRegistry } = mountWithSaveRegistry()
    await flushPromises()

    expect(wrapper.findAll('[data-testid^="notification-channel-"]')).toHaveLength(2)
    expect(saveRegistry.dirty.value).toBe(true)
    expect(wrapper.text()).toContain('admin.settings.opsNotifications.duplicateChannelsNotice')
    expect(
      (
        wrapper.get('[data-testid="notification-channel-email"] textarea')
          .element as HTMLTextAreaElement
      ).value,
    ).toBe('ops@example.com\nreports@example.com')

    await expect(saveRegistry.saveDirty()).resolves.toBe(true)
    await flushPromises()

    const update = updateConfig.mock.calls[0][0]
    expect(update.channels).toHaveLength(2)
    expect(update.channels[0]).toMatchObject({
      id: 'email-alerts',
      events: ['ops.alert', 'ops.report'],
      recipients: ['ops@example.com', 'reports@example.com'],
      min_severity: 'warning',
      rate_limit_per_hour: 5,
    })
    expect(update.channels[1]).toMatchObject({
      id: 'feishu-current',
      name: 'admin.ops.settings.channels.feishuDefault',
      type: 'feishu',
      enabled: true,
      events: ['ops.alert', 'ops.report'],
      min_severity: 'warning',
      webhook_url: '',
      sign_secret: '',
    })
    expect(wrapper.text()).not.toContain('admin.settings.opsNotifications.duplicateChannelsNotice')
    wrapper.unmount()
  })

  // The email channel accepts multiple line-separated recipients in its editable field.
  // Saving serializes each normalized address into the API recipient array.
  it('saves multiple recipient addresses in the single email channel', async () => {
    const { wrapper, saveRegistry } = mountWithSaveRegistry()
    await flushPromises()

    await wrapper
      .get('[data-testid="notification-channel-email"] textarea')
      .setValue('first@example.com\nsecond@example.com')
    await expect(saveRegistry.saveDirty()).resolves.toBe(true)
    await flushPromises()

    const emailUpdate = updateConfig.mock.calls[0][0].channels.find(
      (channel: { type: string }) => channel.type === 'email',
    )
    expect(emailUpdate.recipients).toEqual(['first@example.com', 'second@example.com'])
    wrapper.unmount()
  })

  // Discarding changes through the shared registry reloads persisted channel values.
  // It also clears the dirty state without invoking the update API.
  it('discards channel edits through the shared settings registry', async () => {
    const { wrapper, saveRegistry } = mountWithSaveRegistry()
    await flushPromises()

    await wrapper
      .get('[data-testid="notification-channel-email"] textarea')
      .setValue('temporary@example.com')
    expect(saveRegistry.dirty.value).toBe(true)

    await saveRegistry.discardDirty()
    await flushPromises()

    expect(getConfig).toHaveBeenCalledTimes(2)
    expect(
      (
        wrapper.get('[data-testid="notification-channel-email"] textarea')
          .element as HTMLTextAreaElement
      ).value,
    ).toBe('')
    expect(saveRegistry.dirty.value).toBe(false)
    wrapper.unmount()
  })
})
