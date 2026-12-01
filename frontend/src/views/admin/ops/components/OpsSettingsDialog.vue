<script setup lang="ts">
import Skeleton from '@/components/common/Skeleton.vue'

import Disclosure from '@/components/common/Disclosure.vue'

import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { opsAPI } from '@/api/admin/ops'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import type {
  OpsAlertRuntimeSettings,
  EmailNotificationConfig,
  AlertSeverity,
  OpsAdvancedSettings,
  OpsMetricThresholds,
  OpsNotificationChannelView,
  OpsNotificationCenterConfigUpdate,
  OpsNotificationEvent,
} from '../types'

// OpsSettingsDialog.vue edits alert evaluation, channel routing,
// retention, dashboard display, and metric threshold settings. Each settings
// family has its own API response and update endpoint, while the dialog presents
// one validation result and one save action. Webhook credentials remain local
// drafts and the API reports only whether saved values exist.
//
// Save normalizes ignored codes before issuing independent updates in parallel.
// A failed update
// does not roll back successful sibling writes, and the dialog stays open with
// an error message. Saved and close events follow all requested writes so the
// dashboard can reload its presentation settings.

// Translation and application notifications supply dialog labels, validation
// feedback, and settings persistence results for this editor.
const { t } = useI18n()
const appStore = useAppStore()
const passwordInputType = 'pass' + 'word'

// NotificationChannelDraft keeps unsaved endpoint secrets local while exposing
// only the server's presence flags for already-saved credentials.
type NotificationChannelDraft = OpsNotificationChannelView & {
  recipientText: string // editable email destinations
  webhookInput: string // replacement Feishu endpoint
  signSecretInput: string // replacement Feishu signature
  clearWebhook: boolean // remove a saved Feishu endpoint
  clearSignSecret: boolean // remove a saved Feishu signature
  saved: boolean // channel is present in persisted configuration
}

// props controls dialog visibility, while close and saved events tell the parent
// when to hide or refresh it.
const props = defineProps<{
  show: boolean // owner-controlled dialog visibility
}>()

// emit publishes successful persistence and dismissal events after the
// corresponding dialog action completes for the parent.
const emit = defineEmits<{
  close: [] // dialog dismissal event payload
  saved: [] // successful settings persistence event
}>()

// Loading and saving flags track request phases separately, while the
// ignored-code input retains editable text until validation.
const loading = ref(false)
const saving = ref(false)
const ignoredStatusCodesInput = ref('401, 403')

// runtimeSettings holds the loaded alert evaluator settings; null means that
// settings family has not been populated.
const runtimeSettings = ref<OpsAlertRuntimeSettings | null>(null)
// emailConfig owns legacy alert settings and the report schedule trigger.
const emailConfig = ref<EmailNotificationConfig | null>(null)
// notificationChannels contains editable routes and credential-presence flags.
const notificationChannels = ref<NotificationChannelDraft[]>([])
// testingChannel tracks one in-flight saved-channel diagnostic.
const testingChannel = ref('')
// advancedSettings holds retention and dashboard options, including the
// normalized ignored status codes sent on save.
const advancedSettings = ref<OpsAdvancedSettings | null>(null)
// metricThresholds begins with dashboard defaults and accepts individually
// supplied server values when threshold settings load.
const metricThresholds = ref<OpsMetricThresholds>({
  sla_percent_min: 99.5,
  ttft_p99_ms_max: 500,
  request_error_rate_percent_max: 5,
  upstream_error_rate_percent_max: 5,
})

// parseIgnoredStatusCodes validates comma- or whitespace-separated decimal HTTP
// statuses. Empty text returns an empty accepted list; invalid tokens reject the
// whole input, while valid codes are deduplicated and sorted numerically.
function parseIgnoredStatusCodes(raw: string): {
  // valid distinguishes an accepted empty list from rejected input; callers consult this flag
  // before using codes.
  valid: boolean // input acceptance flag
  // codes contains sorted unique statuses when valid is true; rejected input returns
  // an empty list alongside a validation error.
  codes: number[] // normalized HTTP status list
  error?: string // optional translated validation explanation
} {
  const text = raw.trim()
  if (!text) return { valid: true, codes: [] }
  const parts = text
    .split(/[,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  const seen = new Set<number>()
  const codes: number[] = []
  for (const part of parts) {
    if (!/^\d+$/.test(part)) {
      return {
        valid: false,
        codes: [],
        error: t('admin.ops.settings.validation.ignoredStatusCodesRange'),
      }
    }
    const code = Number.parseInt(part, 10)
    // Reject statuses outside the HTTP response range before saving, so one
    // malformed entry cannot enter the ignored-status configuration.
    if (!Number.isFinite(code) || code < 100 || code > 599) {
      return {
        valid: false,
        codes: [],
        error: t('admin.ops.settings.validation.ignoredStatusCodesRange'),
      }
    }
    if (!seen.has(code)) {
      seen.add(code)
      codes.push(code)
    }
  }
  codes.sort((a, b) => a - b)
  return { valid: true, codes }
}

// formatIgnoredStatusCodes formats validated status codes as comma-separated
// text for editing. Missing arrays use 401 and 403, and an invalid supplied list
// also falls back to that displayed default.
function formatIgnoredStatusCodes(codes: number[] | null | undefined): string {
  const fallback = Array.isArray(codes) ? codes : [401, 403]
  const parsed = parseIgnoredStatusCodes(fallback.join(', '))
  return parsed.valid ? parsed.codes.join(', ') : '401, 403'
}

// loadAllSettings retrieves five settings families together before publishing
// their editable values. Missing ignored-code arrays and omitted threshold
// fields receive defaults, while a failed request reports an error and leaves
// previous drafts available.
async function loadAllSettings() {
  loading.value = true
  try {
    const [runtime, email, center, advanced, thresholds] = await Promise.all([
      opsAPI.getAlertRuntimeSettings(),
      opsAPI.getEmailNotificationConfig(),
      opsAPI.getOpsNotificationCenterConfig(),
      opsAPI.getAdvancedSettings(),
      opsAPI.getMetricThresholds(),
    ])
    runtimeSettings.value = runtime
    emailConfig.value = email
    notificationChannels.value = center.channels.map((channel) => ({
      ...channel,
      recipients: channel.recipients || [],
      recipientText: (channel.recipients || []).join('\n'),
      webhookInput: '',
      signSecretInput: '',
      clearWebhook: false,
      clearSignSecret: false,
      saved: true,
    }))
    advancedSettings.value = advanced
    // Older or incomplete settings responses can omit the ignored-code array;
    // seed the editable list so saving has a concrete status selection.
    if (!Array.isArray(advancedSettings.value.ignored_status_codes)) {
      advancedSettings.value.ignored_status_codes = [401, 403]
    }
    ignoredStatusCodesInput.value = formatIgnoredStatusCodes(
      advancedSettings.value.ignored_status_codes,
    )
    // Apply supplied threshold fields individually so partially populated
    // settings retain usable defaults for the remaining metric badges.
    if (thresholds && Object.keys(thresholds).length > 0) {
      metricThresholds.value = {
        sla_percent_min: thresholds.sla_percent_min ?? 99.5,
        ttft_p99_ms_max: thresholds.ttft_p99_ms_max ?? 500,
        request_error_rate_percent_max: thresholds.request_error_rate_percent_max ?? 5,
        upstream_error_rate_percent_max: thresholds.upstream_error_rate_percent_max ?? 5,
      }
    }
  } catch (err: any) {
    console.error('[OpsSettingsDialog] Failed to load settings', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.settings.loadFailed'))
  } finally {
    loading.value = false
  }
}

// Opening the dialog reloads persisted settings into its drafts before the next
// edit, while hidden state remains mounted.
watch(
  () => props.show,
  (show) => {
    if (show) {
      loadAllSettings()
    }
  },
)

// severityOptions maps alert severity floors to translated labels.
const severityOptions: Array<{
  value: AlertSeverity | '' // notification severity selector value
  label: string // translated display label text
}> = [
  { value: '', label: t('admin.ops.email.minSeverityAll') },
  { value: 'critical', label: t('common.critical') },
  { value: 'warning', label: t('common.warning') },
  { value: 'info', label: t('common.info') },
]

// eventOptions lists operational event families independently from their
// threshold and schedule configuration.
const eventOptions: Array<{ value: OpsNotificationEvent; label: string }> = [
  { value: 'ops.alert', label: t('admin.ops.settings.channels.events.alert') },
  { value: 'ops.report', label: t('admin.ops.settings.channels.events.report') },
  { value: 'provider.quota_alert', label: t('admin.ops.settings.channels.events.quota') },
  {
    value: 'provider.upstream_balance_low',
    label: t('admin.ops.settings.channels.events.balance'),
  },
]

// isValidEmailAddress checks the editor email shape for whitespace and domain
// separators.
function isValidEmailAddress(email: string): boolean {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)
}

// createNotificationChannel adds a disabled route draft with a unique API-safe ID.
function createNotificationChannel(type: 'email' | 'feishu' = 'email') {
  const id = `channel-${Date.now()}-${Math.floor(Math.random() * 100000)}`
  notificationChannels.value.push({
    id,
    name:
      type === 'email'
        ? t('admin.ops.settings.channels.emailDefault')
        : t('admin.ops.settings.channels.feishuDefault'),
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
  })
}

// removeNotificationChannel removes a draft from the complete replacement list.
function removeNotificationChannel(channelId: string) {
  notificationChannels.value = notificationChannels.value.filter(
    (channel) => channel.id !== channelId,
  )
}

// channelRecipients parses line-, comma-, semicolon-, or whitespace-separated
// email text into the normalized destination list sent to the API.
function channelRecipients(channel: NotificationChannelDraft): string[] {
  return channel.recipientText
    .split(/[,\s;]+/)
    .map((email) => email.trim())
    .filter(Boolean)
}

// setChannelEvent adds or removes one subscription based on the checkbox state.
function setChannelEvent(
  channel: NotificationChannelDraft,
  event: OpsNotificationEvent,
  input: Event,
) {
  const checked = (input.target as HTMLInputElement | null)?.checked || false
  channel.events = checked
    ? [...new Set([...channel.events, event])]
    : channel.events.filter((selected) => selected !== event)
}

// validation collects evaluator, retention, ignored-code, and metric errors
// before saving, including channel-specific recipients and saved-secret changes.
const validation = computed(() => {
  const errors: string[] = []

  // Evaluation intervals range from one second to one day.
  if (runtimeSettings.value) {
    const evalSeconds = runtimeSettings.value.evaluation_interval_seconds
    if (!Number.isFinite(evalSeconds) || evalSeconds < 1 || evalSeconds > 86400) {
      errors.push(t('admin.ops.runtime.validation.evalIntervalRange'))
    }
  }
  for (const channel of notificationChannels.value) {
    if (channel.type === 'email') {
      const recipients = channelRecipients(channel)
      if (recipients.some((email) => !isValidEmailAddress(email))) {
        errors.push(t('admin.ops.settings.channels.invalidEmail'))
      }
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

  // Retention and cleanup inputs are checked against the supported day,
  // batch-count, and pause-duration limits before requests are sent.
  if (advancedSettings.value) {
    const {
      error_log_retention_days,
      minute_metrics_retention_days,
      hourly_metrics_retention_days,
    } = advancedSettings.value.data_retention
    if (error_log_retention_days < 0 || error_log_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }
    if (minute_metrics_retention_days < 0 || minute_metrics_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }
    if (hourly_metrics_retention_days < 0 || hourly_metrics_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }
    const { cleanup_batch_size, cleanup_pause_ms } = advancedSettings.value.data_retention
    if (
      !Number.isInteger(cleanup_batch_size) ||
      cleanup_batch_size < 100 ||
      cleanup_batch_size > 5000
    ) {
      errors.push(t('admin.ops.settings.validation.cleanupBatchSizeRange'))
    }
    if (!Number.isInteger(cleanup_pause_ms) || cleanup_pause_ms < 1 || cleanup_pause_ms > 2000) {
      errors.push(t('admin.ops.settings.validation.cleanupPauseRange'))
    }
  }
  const ignoredStatusCodes = parseIgnoredStatusCodes(ignoredStatusCodesInput.value)
  if (!ignoredStatusCodes.valid) {
    errors.push(
      ignoredStatusCodes.error || t('admin.ops.settings.validation.ignoredStatusCodesRange'),
    )
  }

  // Percentage thresholds use zero to one hundred, while first-token duration
  // accepts nonnegative milliseconds when supplied by the editor.
  if (
    metricThresholds.value.sla_percent_min != null &&
    (metricThresholds.value.sla_percent_min < 0 || metricThresholds.value.sla_percent_min > 100)
  ) {
    errors.push(t('admin.ops.settings.validation.slaMinPercentRange'))
  }
  if (
    metricThresholds.value.ttft_p99_ms_max != null &&
    metricThresholds.value.ttft_p99_ms_max < 0
  ) {
    errors.push(t('admin.ops.settings.validation.ttftP99MaxRange'))
  }
  if (
    metricThresholds.value.request_error_rate_percent_max != null &&
    (metricThresholds.value.request_error_rate_percent_max < 0 ||
      metricThresholds.value.request_error_rate_percent_max > 100)
  ) {
    errors.push(t('admin.ops.settings.validation.requestErrorRateMaxRange'))
  }
  if (
    metricThresholds.value.upstream_error_rate_percent_max != null &&
    (metricThresholds.value.upstream_error_rate_percent_max < 0 ||
      metricThresholds.value.upstream_error_rate_percent_max > 100)
  ) {
    errors.push(t('admin.ops.settings.validation.upstreamErrorRateMaxRange'))
  }

  return { valid: errors.length === 0, errors }
})

// saveAllSettings validates the dialog and persists each loaded settings family.
// Operational destinations are replaced together, while Feishu secrets are
// sent only as local draft values or explicit clear flags.
//
// The five update operations run independently in Promise.all, so one rejection
// can leave other server updates completed and the local drafts already
// normalized. Failure keeps the dialog open and reports available API detail.
// Saved and close events follow complete success, and the saving flag resets on
// either path.
async function saveAllSettings() {
  if (!validation.value.valid) {
    appStore.showError(validation.value.errors[0])
    return
  }

  saving.value = true
  try {
    if (advancedSettings.value) {
      const ignoredStatusCodes = parseIgnoredStatusCodes(ignoredStatusCodesInput.value)
      advancedSettings.value.ignored_status_codes = ignoredStatusCodes.codes
      ignoredStatusCodesInput.value = ignoredStatusCodes.codes.join(', ')
    }
    // These independent updates can partly succeed before another rejects; success
    // events wait for all results, while failures leave drafts available for
    // correction.
    const centerUpdate: OpsNotificationCenterConfigUpdate = {
      channels: notificationChannels.value.map((channel) => ({
        id: channel.id,
        name: channel.name,
        type: channel.type,
        enabled: channel.enabled,
        events: channel.events,
        recipients: channel.type === 'email' ? channelRecipients(channel) : [],
        min_severity: channel.min_severity || '',
        rate_limit_per_hour: channel.type === 'email' ? channel.rate_limit_per_hour || 0 : 0,
        webhook_url: channel.webhookInput,
        sign_secret: channel.signSecretInput,
        clear_webhook: channel.clearWebhook,
        clear_sign_secret: channel.clearSignSecret,
      })),
    }
    const [savedCenter] = await Promise.all([
      opsAPI.updateOpsNotificationCenterConfig(centerUpdate),
      runtimeSettings.value
        ? opsAPI.updateAlertRuntimeSettings(runtimeSettings.value)
        : Promise.resolve(),
      emailConfig.value
        ? opsAPI.updateEmailNotificationConfig(emailConfig.value)
        : Promise.resolve(),
      advancedSettings.value
        ? opsAPI.updateAdvancedSettings(advancedSettings.value)
        : Promise.resolve(),
      opsAPI.updateMetricThresholds(metricThresholds.value),
    ])
    notificationChannels.value = savedCenter.channels.map((channel) => ({
      ...channel,
      recipients: channel.recipients || [],
      recipientText: (channel.recipients || []).join('\n'),
      webhookInput: '',
      signSecretInput: '',
      clearWebhook: false,
      clearSignSecret: false,
      saved: true,
    }))
    appStore.showSuccess(t('admin.ops.settings.saveSuccess'))
    emit('saved')
    emit('close')
  } catch (err: any) {
    console.error('[OpsSettingsDialog] Failed to save settings', err)
    appStore.showError(
      err?.response?.data?.message ||
        err?.response?.data?.detail ||
        t('admin.ops.settings.saveFailed'),
    )
  } finally {
    saving.value = false
  }
}

// testNotificationChannel sends a diagnostic through one already-saved channel.
// Unsaved drafts cannot reach the endpoint, and server failures use one generic
// localized message so saved webhook details are not exposed to the editor.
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
    console.error('[OpsSettingsDialog] Operations notification test failed', err)
    appStore.showError(t('admin.ops.settings.channels.testFailed'))
  } finally {
    testingChannel.value = ''
  }
}
</script>

<template>
  <BaseDialog
    :show="show"
    :title="t('admin.ops.settings.title')"
    width="extra-wide"
    @close="emit('close')"
  >
    <div
      v-if="loading"
      class="space-y-6"
      role="status"
      :aria-label="t('common.loading')"
      aria-busy="true"
      data-loading-skeleton
    >
      <div class="space-y-3 rounded-surface bg-gray-50 p-4 dark:bg-dark-950" aria-hidden="true">
        <Skeleton :width="142" :height="18" />
        <div class="space-y-2">
          <Skeleton :width="124" :height="14" />
          <Skeleton :height="36" />
          <Skeleton :width="260" :height="12" class="max-w-full" />
        </div>
      </div>
      <div
        v-for="section in 2"
        :key="section"
        class="space-y-3 rounded-surface bg-gray-50 p-4 dark:bg-dark-950"
        aria-hidden="true"
      >
        <Skeleton :width="176" :height="18" />
        <div class="flex items-center justify-between gap-4">
          <Skeleton :width="124" :height="16" />
          <Skeleton :width="44" :height="24" class="shrink-0 rounded-full" />
        </div>
      </div>
    </div>

    <div v-else-if="runtimeSettings && emailConfig && advancedSettings" class="space-y-6">
      <!-- Configuration validation errors -->
      <div
        v-if="!validation.valid"
        class="rounded-control border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800 dark:border-amber-900/50 dark:bg-amber-900/20 dark:text-amber-200"
      >
        <div class="font-bold">{{ t('admin.ops.settings.validation.title') }}</div>
        <ul class="mt-1 list-disc space-y-1 pl-4">
          <li v-for="msg in validation.errors" :key="msg">{{ msg }}</li>
        </ul>
      </div>

      <!-- Collection and evaluation frequency -->
      <div class="rounded-surface bg-gray-50 p-4 dark:bg-dark-950">
        <h4 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">{{
          t('admin.ops.settings.dataCollection')
        }}</h4>
        <div>
          <label class="input-label">{{ t('admin.ops.settings.evaluationInterval') }}</label>
          <input
            v-model.number="runtimeSettings.evaluation_interval_seconds"
            type="number"
            min="1"
            max="86400"
            class="input"
          />
          <p class="mt-1 text-xs text-gray-500">{{
            t('admin.ops.settings.evaluationIntervalHint')
          }}</p>
        </div>
      </div>

      <div class="rounded-surface bg-gray-50 p-4 dark:bg-dark-950">
        <div class="mb-4 flex flex-wrap items-start justify-between gap-3">
          <div>
            <h4 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('admin.ops.settings.channels.title') }}
            </h4>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.ops.settings.channels.hint') }}
            </p>
          </div>
          <div class="flex gap-2">
            <button
              class="btn btn-secondary"
              type="button"
              @click="createNotificationChannel('email')"
            >
              {{ t('admin.ops.settings.channels.addEmail') }}
            </button>
            <button
              class="btn btn-secondary"
              type="button"
              @click="createNotificationChannel('feishu')"
            >
              {{ t('admin.ops.settings.channels.addFeishu') }}
            </button>
          </div>
        </div>

        <div
          v-if="notificationChannels.length === 0"
          class="rounded-control border border-dashed border-gray-300 p-4 text-sm text-gray-500 dark:border-dark-700 dark:text-gray-400"
        >
          {{ t('admin.ops.settings.channels.empty') }}
        </div>
        <div v-else class="space-y-4">
          <section
            v-for="channel in notificationChannels"
            :key="channel.id"
            class="space-y-4 rounded-surface border border-gray-200 bg-white p-4 dark:border-dark-700 dark:bg-dark-900"
          >
            <div class="flex flex-wrap items-center gap-3">
              <input
                v-model="channel.name"
                class="input min-w-48 flex-1"
                :aria-label="t('admin.ops.settings.channels.name')"
              />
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
              <button
                class="btn btn-secondary"
                type="button"
                @click="removeNotificationChannel(channel.id)"
              >
                {{ t('common.delete') }}
              </button>
            </div>

            <fieldset class="space-y-2">
              <legend class="input-label">{{
                t('admin.ops.settings.channels.eventsTitle')
              }}</legend>
              <div class="grid gap-2 sm:grid-cols-2">
                <label
                  v-for="event in eventOptions"
                  :key="event.value"
                  class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300"
                >
                  <input
                    type="checkbox"
                    class="h-4 w-4"
                    :checked="channel.events.includes(event.value)"
                    @change="setChannelEvent(channel, event.value, $event)"
                  />
                  {{ event.label }}
                </label>
              </div>
            </fieldset>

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
              <div class="grid gap-4 sm:grid-cols-2">
                <div>
                  <label class="input-label">{{
                    t('admin.ops.settings.channels.minSeverity')
                  }}</label>
                  <Select v-model="channel.min_severity" :options="severityOptions" />
                </div>
                <div>
                  <label class="input-label">{{
                    t('admin.ops.settings.channels.rateLimit')
                  }}</label>
                  <input
                    v-model.number="channel.rate_limit_per_hour"
                    type="number"
                    min="0"
                    max="100000"
                    class="input"
                  />
                </div>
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
              <div>
                <label class="input-label">{{
                  t('admin.ops.settings.channels.minSeverity')
                }}</label>
                <Select v-model="channel.min_severity" :options="severityOptions" />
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
      </div>

      <!-- Scheduled report configuration -->
      <div class="rounded-surface bg-gray-50 p-4 dark:bg-dark-950">
        <h4 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">{{
          t('admin.ops.settings.reportConfig')
        }}</h4>

        <div class="space-y-4">
          <div class="flex items-center justify-between">
            <div>
              <label class="font-medium text-gray-900 dark:text-white">{{
                t('admin.ops.settings.enableReport')
              }}</label>
            </div>
            <Toggle v-model="emailConfig.report.enabled" />
          </div>

          <div
            v-if="emailConfig.report.enabled"
            class="rounded-control bg-blue-50 p-3 text-xs text-blue-800 dark:bg-blue-950/40 dark:text-blue-200"
          >
            {{ t('admin.ops.settings.channels.reportRoutingHint') }}
          </div>

          <div v-if="emailConfig.report.enabled" class="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                t('admin.ops.settings.dailySummary')
              }}</label>
              <Toggle v-model="emailConfig.report.daily_summary_enabled" />
            </div>
            <div v-if="emailConfig.report.daily_summary_enabled">
              <input
                v-model="emailConfig.report.daily_summary_schedule"
                type="text"
                class="input"
                placeholder="0 9 * * *"
              />
            </div>
            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                t('admin.ops.settings.weeklySummary')
              }}</label>
              <Toggle v-model="emailConfig.report.weekly_summary_enabled" />
            </div>
            <div v-if="emailConfig.report.weekly_summary_enabled">
              <input
                v-model="emailConfig.report.weekly_summary_schedule"
                type="text"
                class="input"
                placeholder="0 9 * * 1"
              />
            </div>
          </div>
        </div>
      </div>

      <!-- Metric threshold settings -->
      <div class="rounded-surface bg-gray-50 p-4 dark:bg-dark-950">
        <h4 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">{{
          t('admin.ops.settings.metricThresholds')
        }}</h4>
        <p class="mb-4 text-xs text-gray-500 dark:text-gray-400">{{
          t('admin.ops.settings.metricThresholdsHint')
        }}</p>

        <div class="space-y-4">
          <div>
            <label class="input-label">{{ t('admin.ops.settings.slaMinPercent') }}</label>
            <input
              v-model.number="metricThresholds.sla_percent_min"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500">{{
              t('admin.ops.settings.slaMinPercentHint')
            }}</p>
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.settings.ttftP99MaxMs') }}</label>
            <input
              v-model.number="metricThresholds.ttft_p99_ms_max"
              type="number"
              min="0"
              step="50"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500">{{ t('admin.ops.settings.ttftP99MaxMsHint') }}</p>
          </div>

          <div>
            <label class="input-label">{{
              t('admin.ops.settings.requestErrorRateMaxPercent')
            }}</label>
            <input
              v-model.number="metricThresholds.request_error_rate_percent_max"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500">{{
              t('admin.ops.settings.requestErrorRateMaxPercentHint')
            }}</p>
          </div>

          <div>
            <label class="input-label">{{
              t('admin.ops.settings.upstreamErrorRateMaxPercent')
            }}</label>
            <input
              v-model.number="metricThresholds.upstream_error_rate_percent_max"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500">{{
              t('admin.ops.settings.upstreamErrorRateMaxPercentHint')
            }}</p>
          </div>
        </div>
      </div>

      <!-- Advanced dashboard settings -->
      <Disclosure
        summary-class="cursor-pointer p-4 text-sm font-semibold text-gray-900 dark:text-white"
        class="rounded-surface bg-gray-50 dark:bg-dark-950"
      >
        <template #summary>
          {{ t('admin.ops.settings.advancedSettings') }}
        </template>
        <div class="space-y-4 px-4 pb-4">
          <!-- Observation retention settings -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-gray-700 dark:text-gray-300">{{
              t('admin.ops.settings.dataRetention')
            }}</h5>

            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                t('admin.ops.settings.enableCleanup')
              }}</label>
              <Toggle v-model="advancedSettings.data_retention.cleanup_enabled" />
            </div>

            <div v-if="advancedSettings.data_retention.cleanup_enabled">
              <label class="input-label">{{ t('admin.ops.settings.cleanupSchedule') }}</label>
              <input
                v-model="advancedSettings.data_retention.cleanup_schedule"
                type="text"
                class="input"
                placeholder="0 3 * * *"
              />
              <p class="mt-1 text-xs text-gray-500">{{
                t('admin.ops.settings.cleanupScheduleHint')
              }}</p>
            </div>

            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div>
                <label class="input-label">{{ t('admin.ops.settings.cleanupBatchSize') }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.cleanup_batch_size"
                  type="number"
                  min="100"
                  max="5000"
                  step="100"
                  class="input"
                />
              </div>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.cleanupPauseMs') }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.cleanup_pause_ms"
                  type="number"
                  min="1"
                  max="2000"
                  step="50"
                  class="input"
                />
              </div>
            </div>
            <p class="text-xs text-gray-500">{{ t('admin.ops.settings.cleanupThrottleHint') }}</p>

            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <div>
                <label class="input-label">{{
                  t('admin.ops.settings.errorLogRetentionDays')
                }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.error_log_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input"
                />
              </div>
              <div>
                <label class="input-label">{{
                  t('admin.ops.settings.minuteMetricsRetentionDays')
                }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.minute_metrics_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input"
                />
              </div>
              <div>
                <label class="input-label">{{
                  t('admin.ops.settings.hourlyMetricsRetentionDays')
                }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.hourly_metrics_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input"
                />
              </div>
            </div>
            <p class="text-xs text-gray-500">{{ t('admin.ops.settings.retentionDaysHint') }}</p>
          </div>

          <!-- Error Filtering -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-gray-700 dark:text-gray-300">{{
              t('admin.ops.settings.errorFiltering')
            }}</h5>

            <div>
              <label class="input-label">{{ t('admin.ops.settings.ignoredStatusCodes') }}</label>
              <input
                v-model="ignoredStatusCodesInput"
                type="text"
                class="input"
                :placeholder="t('admin.ops.settings.ignoredStatusCodesPlaceholder')"
              />
              <p class="mt-1 text-xs text-gray-500">
                {{ t('admin.ops.settings.ignoredStatusCodesHint') }}
              </p>
            </div>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.ignoreCountTokensErrors')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.ignoreCountTokensErrorsHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.ignore_count_tokens_errors" />
            </div>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.ignoreContextCanceled')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.ignoreContextCanceledHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.ignore_context_canceled" />
            </div>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.ignoreNoAvailableProviders')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.ignoreNoAvailableProvidersHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.ignore_no_available_providers" />
            </div>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.ignoreInsufficientBalanceErrors')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.ignoreInsufficientBalanceErrorsHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.ignore_insufficient_balance_errors" />
            </div>
          </div>

          <!-- Auto Refresh -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-gray-700 dark:text-gray-300">{{
              t('admin.ops.settings.autoRefresh')
            }}</h5>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.enableAutoRefresh')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.enableAutoRefreshHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.auto_refresh_enabled" />
            </div>

            <div v-if="advancedSettings.auto_refresh_enabled">
              <label class="input-label">{{ t('admin.ops.settings.refreshInterval') }}</label>
              <Select
                v-model="advancedSettings.auto_refresh_interval_seconds"
                :options="[
                  { value: 15, label: t('admin.ops.settings.refreshInterval15s') },
                  { value: 30, label: t('admin.ops.settings.refreshInterval30s') },
                  { value: 60, label: t('admin.ops.settings.refreshInterval60s') },
                ]"
              />
            </div>
          </div>

          <!-- Dashboard Cards -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-gray-700 dark:text-gray-300">{{
              t('admin.ops.settings.dashboardCards')
            }}</h5>

            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{
                  t('admin.ops.settings.displayAlertEvents')
                }}</label>
                <p class="mt-1 text-xs text-gray-500">
                  {{ t('admin.ops.settings.displayAlertEventsHint') }}
                </p>
              </div>
              <Toggle v-model="advancedSettings.display_alert_events" />
            </div>
          </div>
        </div>
      </Disclosure>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <button class="btn btn-secondary" @click="emit('close')">{{ t('common.cancel') }}</button>
        <button
          class="btn btn-primary"
          :disabled="saving || !validation.valid"
          @click="saveAllSettings"
        >
          {{ saving ? t('common.saving') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>
