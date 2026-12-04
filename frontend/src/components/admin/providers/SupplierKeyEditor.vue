<template>
  <form
    :inert="saving"
    class="space-y-4 rounded-control border border-gray-200 p-4 dark:border-dark-600"
    @submit.prevent="save"
  >
    <p v-if="savedKey" class="font-medium">
      {{ t('admin.providers.supplierPresets.editNamedKey', { name: savedKey.name }) }}
    </p>
    <details v-else class="space-y-2">
      <summary class="cursor-pointer text-sm font-medium">
        {{ t('admin.providers.supplierPresets.pasteKeys') }}
      </summary>
      <label for="supplier-key-paste" class="input-label">{{
        t('admin.providers.keyBatch.pasteLabel')
      }}</label>
      <textarea
        id="supplier-key-paste"
        v-model="paste"
        rows="3"
        class="input font-mono"
        autocomplete="off"
        :placeholder="t('admin.providers.keyBatch.pastePlaceholder')"
      ></textarea>
      <p class="input-hint">{{ t('admin.providers.supplierPresets.pasteHint') }}</p>
      <button type="button" class="btn btn-secondary btn-sm" @click="importRows">
        {{ t('admin.providers.keyBatch.importPaste') }}
      </button>
    </details>

    <div v-if="protocolCatalogError" class="flex flex-wrap items-center gap-2" role="alert">
      <p class="text-sm">{{ t('admin.providers.supplierPresets.protocolLoadFailed') }}</p>
      <button type="button" class="btn btn-secondary btn-sm" @click="loadProtocols">
        {{ t('common.retry') }}
      </button>
    </div>
    <p v-else-if="protocolCatalogLoading" class="input-hint">{{ t('common.loading') }}</p>

    <fieldset
      v-for="(row, index) in rows"
      :key="row.id"
      class="grid min-w-0 items-start gap-3 rounded-control border border-gray-100 px-3 pb-3 dark:border-dark-700 sm:grid-cols-2"
      data-testid="supplier-key-row"
    >
      <legend class="px-1 text-sm font-medium">
        {{
          savedKey
            ? t('admin.providers.supplierPresets.keyDetails')
            : t('admin.providers.supplierPresets.keyRow', { index: index + 1 })
        }}
      </legend>
      <div>
        <label :for="`supplier-key-name-${row.id}`" class="input-label">{{
          t('admin.providers.supplierPresets.keyName')
        }}</label>
        <input
          :id="`supplier-key-name-${row.id}`"
          v-model="row.name"
          class="input"
          maxlength="100"
          required
        />
      </div>
      <div>
        <label :for="`supplier-key-secret-${row.id}`" class="input-label">{{
          t('admin.providers.apiKey')
        }}</label>
        <input
          :id="`supplier-key-secret-${row.id}`"
          v-model="row.apiKey"
          class="input font-mono"
          type="password"
          autocomplete="new-password"
          :required="!savedKey"
          :placeholder="savedKey ? t('admin.providers.supplierPresets.keepKey') : undefined"
        />
      </div>
      <div>
        <label :for="`supplier-key-platform-${row.id}`" class="input-label">{{
          t('admin.providers.supplierPresets.platform')
        }}</label>
        <Select
          :id="`supplier-key-platform-${row.id}`"
          :model-value="row.platform"
          :options="platformOptions"
          :disabled="!platformOptions.length"
          :aria-label="t('admin.providers.supplierPresets.platform')"
          :placeholder="t('admin.providers.supplierPresets.choosePlatform')"
          @update:model-value="selectPlatform(row, $event)"
        />
      </div>
      <div>
        <label :for="`supplier-key-protocol-${row.id}`" class="input-label">{{
          t('admin.providers.supplierPresets.protocol')
        }}</label>
        <Select
          :id="`supplier-key-protocol-${row.id}`"
          v-model="row.protocol"
          :options="protocolOptions(row.platform)"
          :disabled="!row.platform || !protocolCatalog"
          :aria-label="t('admin.providers.supplierPresets.protocol')"
          :placeholder="t('admin.providers.supplierPresets.chooseProtocol')"
        />
      </div>
      <button
        v-if="!savedKey && rows.length > 1"
        type="button"
        class="btn btn-secondary btn-sm justify-self-start"
        :aria-label="t('admin.providers.keyBatch.remove', { index: index + 1 })"
        @click="rows.splice(index, 1)"
      >
        {{ t('common.remove') }}
      </button>
    </fieldset>

    <p v-if="formError" class="text-sm text-red-600" role="alert">{{ formError }}</p>
    <div class="flex flex-wrap justify-between gap-2">
      <button
        v-if="!savedKey"
        type="button"
        class="btn btn-secondary btn-sm"
        :disabled="rows.length >= MAX_KEYS"
        @click="rows.push(makeRow())"
      >
        {{ t('admin.providers.supplierPresets.addRow') }}
      </button>
      <div class="ml-auto flex gap-2">
        <button
          type="button"
          class="btn btn-secondary btn-sm"
          :disabled="saving"
          @click="emit('cancel')"
        >
          {{ t('common.cancel') }}
        </button>
        <button type="submit" class="btn btn-primary btn-sm" :disabled="saving || !protocolCatalog">
          {{ saving ? t('common.loading') : t('common.save') }}
        </button>
      </div>
    </div>
  </form>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import {
  loadProtocolCatalog,
  nativeProtocolOptions,
  protocolCatalog,
  protocolCatalogError,
  protocolCatalogLoading,
  protocolName,
} from '@/api/admin/protocolCapabilities'
import type {
  ProviderPlatform,
  ProviderSupplierKey,
  ProviderSupplierKeyInput,
} from '@/api/admin/providers.types'
import type { ProtocolID } from '@/api/protocols.types'
import Select from '@/components/common/Select.vue'
import { extractI18nErrorMessage } from '@/utils/apiError'
import { platformLabel } from '@/utils/platformColors'
import { parseProviderKeyBatch } from '@/utils/providerKeyBatch'

// SupplierKeyEditor.vue manages write-only API Key drafts under one supplier.
// Every row selects its own platform and protocol. Saving a new batch submits
// the rows together, while editing one key can omit the replacement secret.

// SupplierKeyDraft keeps a named key and its selected protocol in one row.
interface SupplierKeyDraft {
  id: number // Stable row identity.
  name: string // Editable key name.
  apiKey: string // Unsaved secret text.
  platform: ProviderPlatform | null // Selected platform adapter.
  protocol: ProtocolID | null // Selected native protocol.
}

const props = defineProps<{
  supplierId: number // Parent supplier identifier.
  savedKey?: ProviderSupplierKey // Editing metadata without ciphertext or plaintext.
}>()
const emit = defineEmits<{
  saved: [keys: ProviderSupplierKey[]] // Persisted display metadata for the parent list.
  cancel: [] // Discard this editor instance.
}>()
const { t } = useI18n()

// MAX_KEYS matches the administrator API's limit for a single atomic save.
const MAX_KEYS = 100

// Draft state belongs to one mounted editor. Reopening it starts with fresh
// secret inputs, even when the same saved key is edited again.
let nextRowId = 0
const rows = ref([makeRow(props.savedKey)])
const paste = ref('')
const saving = ref(false)
const formError = ref('')

// API Key platform choices come from the same native catalog used to validate
// each row, so OAuth-only platforms do not appear in the key editor.
const platformOptions = computed(() => {
  const profiles = protocolCatalog.value?.providers ?? []
  return profiles
    .filter(
      (profile) => profile.type === 'apikey' && !profile.auth_mode && profile.protocols.length,
    )
    .map(({ platform }) => ({
      value: platform as ProviderPlatform,
      label: platformLabel(platform),
    }))
})

// makeRow creates a blank secret input and optionally copies existing metadata.
function makeRow(saved?: ProviderSupplierKey): SupplierKeyDraft {
  nextRowId += 1
  return {
    id: nextRowId,
    name: saved?.name ?? '',
    apiKey: '',
    platform: saved?.platform ?? null,
    protocol: saved?.protocol ?? null,
  }
}

// protocolOptions labels the native API Key protocols available to this platform.
function protocolOptions(platform: ProviderPlatform | null) {
  return nativeProtocolOptions(platform ?? '', 'apikey').map((protocol) => ({
    value: protocol,
    label: protocolName(protocol),
  }))
}

// selectPlatform replaces the row's protocol selection with the sole choice
// when there is one. Platforms with multiple protocols require an explicit choice.
function selectPlatform(row: SupplierKeyDraft, value: unknown) {
  const platform = platformOptions.value.find((option) => option.value === value)?.value
  if (!platform || platform === row.platform) return
  row.platform = platform
  const options = nativeProtocolOptions(platform, 'apikey')
  row.protocol = options.length === 1 ? options[0]! : null
}

// loadProtocols retries the shared catalog. Its error signal remains visible
// in the editor, so an unsuccessful retry leaves the current drafts intact.
function loadProtocols() {
  void loadProtocolCatalog().catch(() => {})
}

// importRows adds named pairs after validating the entire paste. Imported rows
// replace unused placeholders and keep all previously entered key drafts.
function importRows() {
  const result = parseProviderKeyBatch(paste.value)
  if (result.invalidLine !== null) {
    formError.value = t('admin.providers.keyBatch.invalidPasteLine', { line: result.invalidLine })
    return
  }
  if (!result.entries.length) return
  const drafts = rows.value.filter((row) => row.name || row.apiKey || row.platform)
  if (drafts.length + result.entries.length > MAX_KEYS) {
    formError.value = t('admin.providers.supplierPresets.batchLimit', { count: MAX_KEYS })
    return
  }
  rows.value = [...drafts, ...result.entries.map((entry) => ({ ...makeRow(), ...entry }))]
  paste.value = ''
  formError.value = ''
}

// save submits field values only after every row has a valid native protocol.
// Errors keep the editable rows in place. Success returns metadata to the
// parent, which closes the editor and releases the secret drafts.
async function save() {
  if (saving.value || !protocolCatalog.value) return
  formError.value = ''
  const inputs: ProviderSupplierKeyInput[] = []
  for (const [index, row] of rows.value.entries()) {
    const name = row.name.trim()
    const apiKey = row.apiKey.trim()
    const { platform, protocol } = row
    if (
      !name ||
      (!props.savedKey && !apiKey) ||
      !platform ||
      !protocol ||
      !nativeProtocolOptions(platform, 'apikey').includes(protocol)
    ) {
      formError.value = t('admin.providers.supplierPresets.keyFieldsRequired', { index: index + 1 })
      return
    }
    inputs.push({ name, platform, protocol, ...(apiKey && { api_key: apiKey }) })
  }
  saving.value = true
  try {
    const keys = props.savedKey
      ? [
          await adminAPI.providers.updateSupplierKey(
            props.supplierId,
            props.savedKey.id,
            inputs[0]!,
          ),
        ]
      : await adminAPI.providers.addSupplierKeys(props.supplierId, inputs)
    emit('saved', keys)
  } catch (error) {
    formError.value = extractI18nErrorMessage(
      error,
      t,
      'admin.providers.supplierPresets.errors',
      t('admin.providers.supplierPresets.saveKeyFailed'),
    )
  } finally {
    saving.value = false
  }
}
</script>
