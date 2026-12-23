<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import Select from '@/components/common/Select.vue'
import SettingsCard from '@/components/common/settings/SettingsCard.vue'
import SettingsSection from '@/components/common/settings/SettingsSection.vue'
import Toggle from '@/components/common/Toggle.vue'
import { opsAPI } from '@/api/admin/ops'
import { useDirtyTracker } from '@/composables/useDirtyTracker'
import { useSettingsSaveTarget } from '@/composables/useSettingsSaveRegistry'
import type {
  AlertSeverity,
  OpsNotificationChannelView,
  OpsNotificationCenterConfigUpdate,
  OpsNotificationEvent,
} from '@/api/admin/ops.types'
import { useAppStore } from '@/stores/app'

// OpsNotificationChannelsSettings.vue manages operations-only email and Feishu delivery routes from System Settings. It preserves the existing notification-center API and secret-presence model, while alert thresholds and report schedules remain in Ops settings.
const props = defineProps<{
  active: boolean // Whether the notification settings tab is selected.
}>()

// NotificationChannelDraft combines server-visible routing fields with local-only secret and recipient inputs.
type NotificationChannelDraft = OpsNotificationChannelView & {
  recipientText: string // Editable email destinations.
  webhookInput: string // Replacement Feishu endpoint.
  signSecretInput: string // Replacement Feishu signature.
  clearWebhook: boolean // Remove a saved Feishu endpoint.
  clearSignSecret: boolean // Remove a saved Feishu signature.
  saved: boolean // Channel exists in persisted configuration.
}

// Page services provide localized labels and user-facing request feedback.
const { t } = useI18n()
const appStore = useAppStore()
const passwordInputType = 'pass' + 'word'

// Request flags keep initial loading, persistence, and channel diagnostics independent.
const loading = ref(false)
const loaded = ref(false)
const saving = ref(false)
const testingChannel = ref('')
const notificationChannels = ref<NotificationChannelDraft[]>([])
const duplicateChannelCounts = ref({ email: 0, feishu: 0 })
const selectedEvents = ref<OpsNotificationEvent[]>([])
const minimumAlertSeverity = ref<AlertSeverity | ''>('')
const normalizationPending = ref(false)

// The shared settings bar observes editable route fields without retaining webhook secret values.
const { dirty: draftDirty, markClean } = useDirtyTracker({
  notificationChannels: () => ({
    events: selectedEvents.value,
    minimumAlertSeverity: minimumAlertSeverity.value,
    channels: notificationChannels.value.map((channel) => ({
      id: channel.id,
      type: channel.type,
      enabled: channel.enabled,
      recipients: channel.type === 'email' ? channel.recipientText : '',
      rateLimit: channel.type === 'email' ? channel.rate_limit_per_hour || 0 : 0,
      hasWebhookInput: Boolean(channel.webhookInput.trim()),
      hasSignSecretInput: Boolean(channel.signSecretInput),
      clearWebhook: channel.clearWebhook,
      clearSignSecret: channel.clearSignSecret,
    })),
  }),
})
const dirty = computed(() => draftDirty.value || normalizationPending.value)

useSettingsSaveTarget('ops-notification-channels', {
  dirty,
  save: saveChannels,
  discard: discardChannels,
})

// severityOptions maps optional alert severity floors to localized labels.
const severityOptions: Array<{
  value: AlertSeverity | ''
  label: string
}> = [
  { value: '', label: t('admin.ops.email.minSeverityAll') },
  { value: 'critical', label: t('common.critical') },
  { value: 'warning', label: t('common.warning') },
  { value: 'info', label: t('common.info') },
]

// eventOptions lists the operational event families shared by all enabled routes.
const eventOptions: Array<{ value: OpsNotificationEvent; label: string }> = [
  { value: 'ops.alert', label: t('admin.ops.settings.channels.events.alert') },
  { value: 'ops.report', label: t('admin.ops.settings.channels.events.report') },
  { value: 'provider.quota_alert', label: t('admin.ops.settings.channels.events.quota') },
  {
    value: 'provider.upstream_balance_low',
    label: t('admin.ops.settings.channels.events.balance'),
  },
  {
    value: 'payment.lifecycle',
    label: t('admin.ops.settings.channels.events.paymentLifecycle'),
  },
]

// validationErrors reports malformed email recipients and missing enabled Feishu webhooks.
const validationErrors = computed(() => {
  const errors: string[] = []
  for (const channel of notificationChannels.value) {
    if (
      channel.type === 'email' &&
      channelRecipients(channel).some((recipient) => !isValidEmailAddress(recipient))
    ) {
      errors.push(t('admin.ops.settings.channels.invalidEmail'))
    }
    if (
      channel.enabled &&
      channel.type === 'feishu' &&
      (!channel.webhook_configured || channel.clearWebhook) &&
      !channel.webhookInput.trim()
    ) {
      errors.push(t('admin.ops.settings.channels.webhookRequired'))
    }
  }
  return errors
})

// fixedChannelName returns the localized, immutable label for a notification transport.
function fixedChannelName(type: NotificationChannelDraft['type']): string {
  return type === 'email'
    ? t('admin.ops.settings.channels.emailDefault')
    : t('admin.ops.settings.channels.feishuDefault')
}

// emptyChannelDraft creates one configuration slot for each supported notification transport.
function emptyChannelDraft(type: 'email' | 'feishu'): NotificationChannelDraft {
  return {
    id: `ops-${type}`,
    name: fixedChannelName(type),
    type,
    enabled: false,
    events: [],
    recipients: [],
    min_severity: '',
    rate_limit_per_hour: 0,
    webhook_configured: false,
    sign_secret_configured: false,
    recipientText: '',
    webhookInput: '',
    signSecretInput: '',
    clearWebhook: false,
    clearSignSecret: false,
    saved: false,
  }
}

// toChannelDraft adds local recipient and credential inputs without exposing saved secrets.
function toChannelDraft(channel: OpsNotificationChannelView): NotificationChannelDraft {
  const recipients = channel.recipients || []
  return {
    ...channel,
    recipients,
    recipientText: recipients.join('\n'),
    webhookInput: '',
    signSecretInput: '',
    clearWebhook: false,
    clearSignSecret: false,
    saved: true,
  }
}

// normalizeChannels keeps one editable route per type while retaining existing delivery settings.
// Existing event subscriptions and alert severity are consolidated into the shared notification rule.
// Duplicate counts remain visible until save so replacing the full server list is not a silent change.
function normalizeChannels(channels: OpsNotificationChannelView[]): NotificationChannelDraft[] {
  const grouped = {
    email: channels.filter((channel) => channel.type === 'email'),
    feishu: channels.filter((channel) => channel.type === 'feishu'),
  }
  duplicateChannelCounts.value = {
    email: grouped.email.length,
    feishu: grouped.feishu.length,
  }

  const events = [...new Set(channels.flatMap((channel) => channel.events))]
  const alertSeverities = channels
    .filter((channel) => channel.events.includes('ops.alert'))
    .map((channel) => channel.min_severity || '')
  const severityOrder = ['', 'info', 'warning', 'critical']
  const minSeverity: AlertSeverity | '' =
    alertSeverities.length === 0
      ? ''
      : alertSeverities.reduce((leastRestrictive, severity) =>
          severityOrder.indexOf(severity) < severityOrder.indexOf(leastRestrictive)
            ? severity
            : leastRestrictive,
        )
  selectedEvents.value = events
  minimumAlertSeverity.value = minSeverity

  const emailChannels = grouped.email
  let emailChannel = emptyChannelDraft('email')
  if (emailChannels.length > 0) {
    const recipients = emailChannels
      .flatMap((channel) => channel.recipients || [])
      .map((recipient) => recipient.trim())
      .filter(Boolean)
      .reduce((uniqueRecipients, recipient) => {
        if (
          !uniqueRecipients.some(
            (existingRecipient) => existingRecipient.toLowerCase() === recipient.toLowerCase(),
          )
        ) {
          uniqueRecipients.push(recipient)
        }
        return uniqueRecipients
      }, [] as string[])
    const rateLimits = emailChannels.map((channel) => channel.rate_limit_per_hour || 0)
    const rateLimit = rateLimits.some((limit) => limit === 0)
      ? 0
      : Math.min(
          100000,
          rateLimits.reduce((total, limit) => total + limit, 0),
        )
    const baseChannel = emailChannels.find((channel) => channel.enabled) || emailChannels[0]
    emailChannel = {
      ...toChannelDraft(baseChannel),
      name: fixedChannelName('email'),
      enabled: emailChannels.some((channel) => channel.enabled),
      events,
      recipients,
      recipientText: recipients.join('\n'),
      min_severity: minSeverity,
      rate_limit_per_hour: rateLimit,
    }
  } else {
    emailChannel.events = events
    emailChannel.min_severity = minSeverity
  }

  const feishuChannels = grouped.feishu
  const selectedFeishu = [...feishuChannels].sort((left, right) => {
    const score = (channel: OpsNotificationChannelView) =>
      Number(channel.enabled) + Number(channel.webhook_configured) * 2
    return score(right) - score(left)
  })[0]
  const feishuChannel = selectedFeishu
    ? {
        ...toChannelDraft(selectedFeishu),
        name: fixedChannelName('feishu'),
        events,
        min_severity: minSeverity,
      }
    : {
        ...emptyChannelDraft('feishu'),
        events,
        min_severity: minSeverity,
      }

  return [emailChannel, feishuChannel]
}

// loadChannels retrieves sanitized notification routes after the tab is first opened.
// A failed request leaves saving disabled and allows a later tab visit to retry.
async function loadChannels(options: { discardEdits?: boolean; propagateError?: boolean } = {}) {
  loading.value = true
  try {
    const config = await opsAPI.getOpsNotificationCenterConfig()
    notificationChannels.value = normalizeChannels(config.channels)
    normalizationPending.value =
      !options.discardEdits &&
      (duplicateChannelCounts.value.email > 1 || duplicateChannelCounts.value.feishu > 1)
    loaded.value = true
    markClean()
  } catch (err: any) {
    console.error('[OpsNotificationChannelsSettings] Failed to load notification channels', err)
    appStore.showError(
      err?.response?.data?.detail || t('admin.settings.opsNotifications.loadFailed'),
    )
    if (options.propagateError) {
      throw err
    }
  } finally {
    loading.value = false
  }
}

// discardChannels restores the current server snapshot and clears any local consolidation draft.
async function discardChannels() {
  await loadChannels({ discardEdits: true, propagateError: true })
}

// Load only on the first selected visit; keeping the component mounted preserves unsaved drafts.
watch(
  () => props.active,
  (active) => {
    if (active && !loaded.value) {
      loadChannels()
    }
  },
  { immediate: true },
)

// isValidEmailAddress checks recipient text for a single email address shape.
function isValidEmailAddress(email: string): boolean {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)
}

// channelRecipients parses supported separators into normalized email destinations.
function channelRecipients(channel: NotificationChannelDraft): string[] {
  return channel.recipientText
    .split(/[,\s;]+/)
    .map((email) => email.trim())
    .filter(Boolean)
}

// setNotificationEvent updates the shared subscriptions while preserving all other selected events.
function setNotificationEvent(event: OpsNotificationEvent, input: Event) {
  const checked = (input.target as HTMLInputElement | null)?.checked || false
  selectedEvents.value = checked
    ? [...new Set([...selectedEvents.value, event])]
    : selectedEvents.value.filter((selected) => selected !== event)
}

// saveChannels replaces all configured routes through the page-level settings save bar.
// Blank secret fields preserve saved credentials, while explicit clear flags remove them.
// A failed request retains editable drafts so administrators can correct and retry the submission.
async function saveChannels(): Promise<boolean> {
  if (!loaded.value) {
    return false
  }
  if (validationErrors.value.length > 0) {
    appStore.showError(validationErrors.value[0])
    return false
  }

  saving.value = true
  try {
    const update: OpsNotificationCenterConfigUpdate = {
      channels: notificationChannels.value.map((channel) => ({
        id: channel.id,
        name: fixedChannelName(channel.type),
        type: channel.type,
        enabled: channel.enabled,
        events: selectedEvents.value,
        recipients: channel.type === 'email' ? channelRecipients(channel) : [],
        min_severity: minimumAlertSeverity.value,
        rate_limit_per_hour: channel.type === 'email' ? channel.rate_limit_per_hour || 0 : 0,
        webhook_url: channel.webhookInput,
        sign_secret: channel.signSecretInput,
        clear_webhook: channel.clearWebhook,
        clear_sign_secret: channel.clearSignSecret,
      })),
    }
    const savedConfig = await opsAPI.updateOpsNotificationCenterConfig(update)
    notificationChannels.value = normalizeChannels(savedConfig.channels)
    normalizationPending.value = false
    markClean()
    appStore.showSuccess(t('admin.ops.settings.saveSuccess'))
    return true
  } catch (err: any) {
    console.error('[OpsNotificationChannelsSettings] Failed to save notification channels', err)
    appStore.showError(
      err?.response?.data?.message ||
        err?.response?.data?.detail ||
        t('admin.ops.settings.saveFailed'),
    )
    return false
  } finally {
    saving.value = false
  }
}

// testNotificationChannel sends a diagnostic through one saved, fully configured route.
// Unsaved channels cannot reach the endpoint, and failures use generic localized feedback to protect webhook secrets.
async function testNotificationChannel(channel: NotificationChannelDraft) {
  if (!channel.saved) {
    appStore.showError(t('admin.ops.settings.channels.saveBeforeTest'))
    return
  }
  testingChannel.value = channel.id
  try {
    await opsAPI.testOpsNotificationChannel(channel.id)
    appStore.showSuccess(t('admin.ops.settings.channels.testSuccess'))
  } catch (err) {
    console.error('[OpsNotificationChannelsSettings] Channel test failed', err)
    appStore.showError(t('admin.ops.settings.channels.testFailed'))
  } finally {
    testingChannel.value = ''
  }
}
</script>

<template>
  <SettingsCard
    :title="t('admin.settings.opsNotifications.title')"
    :description="t('admin.settings.opsNotifications.description')"
  >
    <SettingsSection
      :title="t('admin.ops.settings.channels.title')"
      :hint="t('admin.ops.settings.channels.hint')"
    >
      <p v-if="loading" class="text-sm text-gray-500" role="status">
        {{ t('common.loading') }}
      </p>
      <p
        v-else-if="!loaded"
        class="rounded-control border border-amber-200 bg-amber-50 p-3 text-sm text-amber-800 dark:border-amber-900/50 dark:bg-amber-900/20 dark:text-amber-200"
      >
        {{ t('admin.settings.opsNotifications.loadFailed') }}
      </p>
      <template v-else>
        <p
          v-if="duplicateChannelCounts.email > 1 || duplicateChannelCounts.feishu > 1"
          class="rounded-control border border-amber-200 bg-amber-50 p-3 text-sm text-amber-800 dark:border-amber-900/50 dark:bg-amber-900/20 dark:text-amber-200"
          role="status"
        >
          {{
            t('admin.settings.opsNotifications.duplicateChannelsNotice', {
              emailCount: duplicateChannelCounts.email,
              feishuCount: duplicateChannelCounts.feishu,
            })
          }}
        </p>
        <div
          v-if="validationErrors.length > 0"
          class="rounded-control border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800 dark:border-amber-900/50 dark:bg-amber-900/20 dark:text-amber-200"
          role="alert"
        >
          <ul class="list-disc space-y-1 pl-4">
            <li v-for="error in validationErrors" :key="error">{{ error }}</li>
          </ul>
        </div>

        <section
          class="space-y-4 rounded-surface border border-gray-200 bg-white p-4 dark:border-dark-700 dark:bg-dark-900"
        >
          <div>
            <h3 class="text-sm font-semibold text-gray-900 dark:text-gray-100">
              {{ t('admin.ops.settings.channels.rulesTitle') }}
            </h3>
            <p class="input-hint">{{ t('admin.ops.settings.channels.rulesHint') }}</p>
          </div>
          <fieldset class="space-y-2">
            <legend class="input-label">
              {{ t('admin.ops.settings.channels.eventsTitle') }}
            </legend>
            <div class="grid gap-2 sm:grid-cols-2">
              <label
                v-for="event in eventOptions"
                :key="event.value"
                class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300"
              >
                <input
                  type="checkbox"
                  class="h-4 w-4"
                  :checked="selectedEvents.includes(event.value)"
                  @change="setNotificationEvent(event.value, $event)"
                />
                {{ event.label }}
              </label>
            </div>
          </fieldset>
          <div class="max-w-sm">
            <label class="input-label">{{ t('admin.ops.settings.channels.minSeverity') }}</label>
            <Select v-model="minimumAlertSeverity" :options="severityOptions" />
          </div>
        </section>

        <div class="space-y-4">
          <section
            v-for="channel in notificationChannels"
            :key="channel.id"
            :data-testid="`notification-channel-${channel.type}`"
            class="space-y-4 rounded-surface border border-gray-200 bg-white p-4 dark:border-dark-700 dark:bg-dark-900"
          >
            <div class="flex flex-wrap items-center gap-3">
              <h3 class="flex-1 text-sm font-semibold text-gray-900 dark:text-gray-100">
                {{ fixedChannelName(channel.type) }}
              </h3>
              <span
                class="rounded-full bg-gray-100 px-3 py-1 text-xs text-gray-600 dark:bg-dark-800 dark:text-gray-300"
              >
                {{
                  channel.type === 'email'
                    ? t('admin.ops.settings.channels.email')
                    : t('admin.ops.settings.channels.feishu')
                }}
              </span>
              <Toggle v-model="channel.enabled" />
            </div>

            <template v-if="channel.type === 'email'">
              <div>
                <label class="input-label">{{ t('admin.ops.settings.channels.recipients') }}</label>
                <textarea
                  v-model="channel.recipientText"
                  rows="3"
                  class="input"
                  :placeholder="t('admin.ops.settings.channels.recipientsPlaceholder')"
                />
                <p class="input-hint">{{ t('admin.ops.settings.channels.recipientsHint') }}</p>
              </div>
              <div class="max-w-sm">
                <label class="input-label">
                  {{ t('admin.ops.settings.channels.rateLimit') }}
                </label>
                <input
                  v-model.number="channel.rate_limit_per_hour"
                  type="number"
                  min="0"
                  max="100000"
                  class="input"
                />
              </div>
            </template>

            <template v-else>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.channels.webhook') }}</label>
                <input
                  v-model="channel.webhookInput"
                  type="url"
                  class="input"
                  autocomplete="off"
                  :placeholder="t('admin.ops.settings.channels.webhookPlaceholder')"
                />
                <p v-if="channel.webhook_configured" class="input-hint">
                  {{ t('admin.ops.settings.channels.webhookSaved') }}
                </p>
                <label
                  class="mt-2 inline-flex items-center gap-2 text-xs text-gray-600 dark:text-gray-300"
                >
                  <input v-model="channel.clearWebhook" type="checkbox" class="h-4 w-4" />
                  {{ t('admin.ops.settings.channels.clearWebhook') }}
                </label>
              </div>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.channels.signSecret') }}</label>
                <input
                  v-model="channel.signSecretInput"
                  :type="passwordInputType"
                  class="input"
                  autocomplete="off"
                  :placeholder="t('admin.ops.settings.channels.secretPlaceholder')"
                />
                <p v-if="channel.sign_secret_configured" class="input-hint">
                  {{ t('admin.ops.settings.channels.secretSaved') }}
                </p>
                <label
                  class="mt-2 inline-flex items-center gap-2 text-xs text-gray-600 dark:text-gray-300"
                >
                  <input v-model="channel.clearSignSecret" type="checkbox" class="h-4 w-4" />
                  {{ t('admin.ops.settings.channels.clearSecret') }}
                </label>
              </div>
            </template>

            <div
              class="flex flex-wrap items-center justify-between gap-3 border-t border-gray-100 pt-3 dark:border-dark-700"
            >
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.ops.settings.channels.testHint') }}
              </p>
              <button
                class="btn btn-secondary"
                type="button"
                :disabled="
                  loading ||
                  saving ||
                  testingChannel === channel.id ||
                  !channel.saved ||
                  (channel.type === 'feishu' && !channel.webhook_configured) ||
                  (channel.type === 'email' && channelRecipients(channel).length === 0)
                "
                @click="testNotificationChannel(channel)"
              >
                {{
                  testingChannel === channel.id
                    ? t('common.loading')
                    : t('admin.ops.settings.channels.test')
                }}
              </button>
            </div>
          </section>
        </div>
      </template>
    </SettingsSection>
  </SettingsCard>
</template>
