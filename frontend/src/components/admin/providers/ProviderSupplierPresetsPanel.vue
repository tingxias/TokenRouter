<template>
  <TablePageLayout v-if="layout === 'table'">
    <template #filters>
      <div class="flex flex-col justify-between gap-2 lg:flex-row lg:items-start">
        <div class="flex min-w-0 flex-1 flex-nowrap items-center gap-2">
          <SearchInput
            v-model="searchQuery"
            class="min-w-0 flex-1 sm:flex-none sm:w-64"
            :placeholder="t('admin.providers.supplierPresets.searchSuppliers')"
          />
          <FilterDropdown :active-count="activeFilterCount" @reset="platformFilter = ''">
            <FilterField
              :label="t('admin.providers.columns.platform')"
              icon="cloud"
              :value-text="selectedPlatformLabel"
              empty-value=""
            >
              <FilterOptions v-model="platformFilter" :options="platformFilterOptions" />
            </FilterField>
          </FilterDropdown>
        </div>
        <div class="flex w-full flex-shrink-0 flex-wrap items-center justify-end gap-2 lg:w-auto">
          <button
            type="button"
            class="btn btn-secondary shrink-0 btn-icon"
            :disabled="loading || actionsLocked"
            :title="t('common.refresh')"
            @click="load"
          >
            <Icon name="refresh" size="sm" :class="loading ? 'animate-spin' : ''" />
          </button>
          <button
            type="button"
            class="btn btn-primary whitespace-nowrap"
            :disabled="busy || loading || loadFailed"
            @click="openNewSupplier"
          >
            <Icon name="plus" size="sm" class="mr-2" />
            {{ t('admin.providers.supplierPresets.addSupplier') }}
          </button>
        </div>
      </div>
    </template>

    <template #table>
      <DataTable
        row-key="id"
        column-order-storage-key="admin-supplier-presets-column-order"
        :columns="columns"
        :data="paginatedPresets"
        :loading="loading"
        :sticky-first-column="false"
      >
        <template #empty>
          <div class="flex flex-col items-center gap-3 p-8 text-center text-sm text-gray-500">
            <template v-if="loadFailed">
              <p>{{ t('admin.providers.supplierPresets.loadFailed') }}</p>
              <button type="button" class="btn btn-secondary" @click="load">
                {{ t('common.retry') }}
              </button>
            </template>
            <p v-else-if="presets.length === 0">
              {{ t('admin.providers.supplierPresets.empty') }}
            </p>
            <p v-else>{{ t('admin.providers.supplierPresets.noMatchingSuppliers') }}</p>
          </div>
        </template>
        <template #cell-name="{ row }">
          <span class="font-medium text-gray-900 dark:text-white">{{ row.name }}</span>
        </template>
        <template #cell-base_url="{ value }">
          <span class="break-all font-mono text-xs text-gray-600 dark:text-dark-300">
            {{ value }}
          </span>
        </template>
        <template #cell-platforms="{ row }">
          <div v-if="supplierPlatforms(row).length" class="flex flex-wrap gap-1.5">
            <span
              v-for="platform in supplierPlatforms(row)"
              :key="platform"
              class="badge badge-gray text-xs"
            >
              {{ platformLabel(platform) }}
            </span>
          </div>
          <span v-else class="text-gray-400">—</span>
        </template>
        <template #cell-key_count="{ row }">
          <button
            type="button"
            class="btn btn-ghost btn-sm"
            :disabled="actionsLocked"
            @click="openKeyManager(row)"
          >
            {{ row.keys.length }} {{ t('admin.providers.supplierPresets.keyCountUnit') }}
          </button>
        </template>
        <template #cell-actions="{ row }">
          <div class="flex flex-wrap items-center gap-1">
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :disabled="actionsLocked"
              @click="editSupplier(row)"
            >
              {{ t('common.edit') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :disabled="actionsLocked"
              @click="openKeyManager(row)"
            >
              {{ t('admin.providers.supplierPresets.manageKeys') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm text-red-600"
              :disabled="actionsLocked"
              @click="pendingDelete = { supplier: row }"
            >
              {{ t('common.delete') }}
            </button>
          </div>
        </template>
      </DataTable>
    </template>

    <template #pagination>
      <Pagination
        v-if="filteredPresets.length"
        :page="pagination.page"
        :total="filteredPresets.length"
        :page-size="pagination.page_size"
        @update:page="pagination.page = $event"
        @update:pageSize="changePageSize"
      />
    </template>
  </TablePageLayout>

  <div v-else class="space-y-5">
    <form
      :inert="busy || !!keyEditor || !!pendingDelete"
      class="grid gap-3 rounded-control border border-gray-200 p-4 dark:border-dark-600 md:grid-cols-[1fr_2fr_auto]"
      @submit.prevent="saveSupplier"
    >
      <div>
        <label for="supplier-preset-name" class="input-label">{{
          t('admin.providers.supplierPresets.name')
        }}</label>
        <input
          id="supplier-preset-name"
          v-model="form.name"
          class="input"
          maxlength="100"
          required
        />
      </div>
      <div>
        <label for="supplier-preset-base-url" class="input-label">{{
          t('admin.providers.supplierPresets.baseUrl')
        }}</label>
        <input
          id="supplier-preset-base-url"
          v-model="form.base_url"
          type="url"
          class="input font-mono"
          required
        />
      </div>
      <div class="flex items-end gap-2">
        <button type="submit" class="btn btn-primary" :disabled="busy || loading || loadFailed">
          {{
            editingSupplierId ? t('common.save') : t('admin.providers.supplierPresets.addSupplier')
          }}
        </button>
        <button
          v-if="editingSupplierId"
          type="button"
          class="btn btn-secondary"
          @click="resetSupplierForm"
        >
          {{ t('common.cancel') }}
        </button>
      </div>
    </form>

    <p class="input-hint">{{ t('admin.providers.supplierPresets.hint') }}</p>

    <div v-if="loading" class="py-8 text-center text-sm text-gray-500">
      {{ t('common.loading') }}
    </div>
    <div v-else-if="loadFailed" class="flex justify-center py-4">
      <button type="button" class="btn btn-secondary" @click="load">{{ t('common.retry') }}</button>
    </div>
    <div v-else-if="presets.length === 0" class="py-8 text-center text-sm text-gray-500">
      {{ t('admin.providers.supplierPresets.empty') }}
    </div>
    <div v-else class="space-y-4">
      <section
        v-for="preset in presets"
        :key="preset.id"
        :aria-labelledby="`supplier-heading-${preset.id}`"
        :data-supplier-id="preset.id"
        class="space-y-3 rounded-control border border-gray-200 p-4 dark:border-dark-600"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0 space-y-1">
            <h2 :id="`supplier-heading-${preset.id}`" class="break-words font-medium">
              {{ preset.name }}
            </h2>
            <p class="break-all font-mono text-xs text-gray-500">{{ preset.base_url }}</p>
          </div>
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :disabled="actionsLocked"
              @click="editSupplier(preset)"
            >
              {{ t('common.edit') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm text-red-600"
              :disabled="actionsLocked"
              @click="pendingDelete = { supplier: preset }"
            >
              {{ t('common.delete') }}
            </button>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="actionsLocked"
              @click="keyEditor = { supplierId: preset.id }"
            >
              {{ t('admin.providers.supplierPresets.addKey') }}
            </button>
          </div>
        </div>

        <ul v-if="preset.keys?.length" class="divide-y divide-gray-100 dark:divide-dark-700">
          <li
            v-for="key in preset.keys"
            :key="key.id"
            class="flex flex-wrap items-center gap-3 py-2"
          >
            <div class="min-w-0 flex-1 break-words">
              <p class="text-sm font-medium">{{ key.name }}</p>
              <p class="text-xs text-gray-500">
                {{ platformLabel(key.platform) }} · {{ protocolName(key.protocol) }}
              </p>
              <div
                class="mt-2 flex flex-wrap items-center gap-1.5"
                data-testid="supplier-key-usage"
              >
                <span
                  v-if="key.providers === null || key.providers === undefined"
                  class="badge badge-gray text-xs"
                >
                  {{ t('admin.providers.supplierPresets.usageUnknown') }}
                </span>
                <template v-else-if="key.providers.length > 0">
                  <span class="badge badge-success text-xs">
                    {{ t('admin.providers.supplierPresets.used') }}
                  </span>
                  <span
                    v-for="provider in key.providers"
                    :key="provider.id"
                    class="badge badge-gray break-all text-xs"
                  >
                    {{ provider.name }}
                  </span>
                </template>
                <span v-else class="badge badge-gray text-xs">
                  {{ t('admin.providers.supplierPresets.unused') }}
                </span>
              </div>
            </div>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :aria-label="t('admin.providers.supplierPresets.editNamedKey', { name: key.name })"
              :disabled="actionsLocked"
              @click="keyEditor = { supplierId: preset.id, key }"
            >
              {{ t('common.edit') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm text-red-600"
              :aria-label="t('admin.providers.supplierPresets.deleteNamedKey', { name: key.name })"
              :disabled="actionsLocked"
              @click="pendingDelete = { supplier: preset, key }"
            >
              {{ t('common.delete') }}
            </button>
          </li>
        </ul>
        <p v-else-if="keyEditor?.supplierId !== preset.id" class="input-hint">
          {{ t('admin.providers.supplierPresets.addKeyBeforeUse') }}
        </p>

        <SupplierKeyEditor
          v-if="keyEditor?.supplierId === preset.id"
          :supplier-id="preset.id"
          :saved-key="keyEditor.key"
          @saved="applySavedKeys(preset, $event)"
          @cancel="keyEditor = null"
        />
      </section>
    </div>
  </div>

  <BaseDialog
    :show="showSupplierDialog"
    :title="
      editingSupplierId
        ? t('admin.providers.supplierPresets.editSupplier')
        : t('admin.providers.supplierPresets.addSupplier')
    "
    width="normal"
    @close="closeSupplierDialog"
  >
    <form id="supplier-preset-dialog-form" class="space-y-4" @submit.prevent="saveSupplier">
      <div>
        <label for="supplier-preset-dialog-name" class="input-label">{{
          t('admin.providers.supplierPresets.name')
        }}</label>
        <input
          id="supplier-preset-dialog-name"
          v-model="form.name"
          class="input"
          maxlength="100"
          required
        />
      </div>
      <div>
        <label for="supplier-preset-dialog-base-url" class="input-label">{{
          t('admin.providers.supplierPresets.baseUrl')
        }}</label>
        <input
          id="supplier-preset-dialog-base-url"
          v-model="form.base_url"
          type="url"
          class="input font-mono"
          required
        />
      </div>
      <p class="input-hint">{{ t('admin.providers.supplierPresets.hint') }}</p>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" @click="closeSupplierDialog">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          form="supplier-preset-dialog-form"
          class="btn btn-primary"
          :disabled="busy || loading || loadFailed"
        >
          {{
            editingSupplierId ? t('common.save') : t('admin.providers.supplierPresets.addSupplier')
          }}
        </button>
      </div>
    </template>
  </BaseDialog>

  <BaseDialog
    :show="keyManagerSupplier !== null"
    :title="
      keyManagerSupplier
        ? t('admin.providers.supplierPresets.manageKeysTitle', { name: keyManagerSupplier.name })
        : t('admin.providers.supplierPresets.manageKeys')
    "
    width="wide"
    @close="closeKeyManager"
  >
    <template v-if="keyManagerSupplier">
      <p class="mb-4 break-all font-mono text-xs text-gray-500">
        {{ keyManagerSupplier.base_url }}
      </p>
      <SupplierKeyEditor
        v-if="keyEditor?.supplierId === keyManagerSupplier.id"
        :supplier-id="keyManagerSupplier.id"
        :saved-key="keyEditor.key"
        @saved="applySavedKeys(keyManagerSupplier, $event)"
        @cancel="keyEditor = null"
      />
      <div v-else class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <p class="text-sm text-gray-500">
            {{ keyManagerSupplier.keys.length }}
            {{ t('admin.providers.supplierPresets.keyCountUnit') }}
          </p>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="actionsLocked"
            @click="keyEditor = { supplierId: keyManagerSupplier.id }"
          >
            {{ t('admin.providers.supplierPresets.addKey') }}
          </button>
        </div>
        <p
          v-if="keyManagerSupplier.keys.length === 0"
          class="py-6 text-center text-sm text-gray-500"
        >
          {{ t('admin.providers.supplierPresets.addKeyBeforeUse') }}
        </p>
        <ul v-else class="divide-y divide-gray-100 dark:divide-dark-700">
          <li
            v-for="key in keyManagerSupplier.keys"
            :key="key.id"
            class="flex flex-wrap items-center gap-3 py-3"
          >
            <div class="min-w-0 flex-1 break-words">
              <p class="text-sm font-medium">{{ key.name }}</p>
              <p class="text-xs text-gray-500">
                {{ platformLabel(key.platform) }} · {{ protocolName(key.protocol) }}
              </p>
              <div
                class="mt-2 flex flex-wrap items-center gap-1.5"
                data-testid="supplier-key-usage"
              >
                <span
                  v-if="key.providers === null || key.providers === undefined"
                  class="badge badge-gray text-xs"
                >
                  {{ t('admin.providers.supplierPresets.usageUnknown') }}
                </span>
                <template v-else-if="key.providers.length > 0">
                  <span class="badge badge-success text-xs">
                    {{ t('admin.providers.supplierPresets.used') }}
                  </span>
                  <span
                    v-for="provider in key.providers"
                    :key="provider.id"
                    class="badge badge-gray break-all text-xs"
                  >
                    {{ provider.name }}
                  </span>
                </template>
                <span v-else class="badge badge-gray text-xs">
                  {{ t('admin.providers.supplierPresets.unused') }}
                </span>
              </div>
            </div>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              :aria-label="t('admin.providers.supplierPresets.editNamedKey', { name: key.name })"
              :disabled="actionsLocked"
              @click="keyEditor = { supplierId: keyManagerSupplier.id, key }"
            >
              {{ t('common.edit') }}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm text-red-600"
              :aria-label="t('admin.providers.supplierPresets.deleteNamedKey', { name: key.name })"
              :disabled="actionsLocked"
              @click="pendingDelete = { supplier: keyManagerSupplier, key }"
            >
              {{ t('common.delete') }}
            </button>
          </li>
        </ul>
      </div>
    </template>
  </BaseDialog>

  <ConfirmDialog
    :show="pendingDelete !== null"
    :title="
      t(
        pendingDelete?.key
          ? 'admin.providers.supplierPresets.deleteKeyTitle'
          : 'admin.providers.supplierPresets.deleteTitle',
      )
    "
    :message="
      t(
        pendingDelete?.key
          ? 'admin.providers.supplierPresets.deleteKeyConfirm'
          : 'admin.providers.supplierPresets.deleteConfirm',
        { name: pendingDelete?.key?.name ?? pendingDelete?.supplier.name },
      )
    "
    :confirm-text="t('common.delete')"
    :cancel-text="t('common.cancel')"
    :danger="true"
    :loading="deleting"
    :z-index="Z_INDEX.MODAL_NESTED"
    @confirm="remove"
    @cancel="pendingDelete = null"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { loadProtocolCatalog, protocolName } from '@/api/admin/protocolCapabilities'
import type {
  ProviderPlatform,
  ProviderSupplierKey,
  ProviderSupplierPreset,
  ProviderSupplierPresetInput,
} from '@/api/admin/providers.types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/table/DataTable.vue'
import type { Column } from '@/components/common/table/types'
import FilterDropdown from '@/components/common/FilterDropdown.vue'
import FilterField from '@/components/common/FilterField.vue'
import FilterOptions from '@/components/common/FilterOptions.vue'
import type { FilterOption } from '@/components/common/filterPanel'
import Icon from '@/components/icons/Icon.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Pagination from '@/components/common/Pagination.vue'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { Z_INDEX } from '@/constants/overlay'
import { extractApiErrorMessage } from '@/utils/apiError'
import { platformLabel } from '@/utils/platformColors'
import { useAppStore } from '@/stores/app'
import SupplierKeyEditor from './SupplierKeyEditor.vue'

// ProviderSupplierPresetsPanel.vue maintains shared supplier endpoints, named API Keys, and current provider usage status.
// The standalone page uses a searchable, platform-filtered table with supplier and key dialogs.
// Provider creation keeps the compact embedded card view, and key writes reload usage metadata before the updated supplier remains visible.

// Props selects the table or embedded-card presentation and controls modal loading.
interface Props {
  // A modal consumer loads only while visible.
  visible?: boolean
  // Card layout preserves the existing provider-creation modal presentation.
  layout?: 'cards' | 'table'
}

// SupplierKeyEditorTarget identifies the supplier and optional key being edited.
interface SupplierKeyEditorTarget {
  supplierId: number // Owning supplier ID.
  key?: ProviderSupplierKey // Existing key when editing.
}

// SupplierDeleteTarget keeps the confirmation scoped to its displayed supplier.
interface SupplierDeleteTarget {
  supplier: ProviderSupplierPreset // Owning supplier metadata.
  key?: ProviderSupplierKey // Selected key if present.
}

const props = withDefaults(defineProps<Props>(), { visible: true, layout: 'cards' })
const emit = defineEmits<{
  changed: [] // Signal to refresh provider creation choices.
}>()

// Panel state retains saved metadata and the active supplier or key target.
// One open key editor locks competing mutations until it succeeds or closes.
const { t } = useI18n()
const appStore = useAppStore()
const presets = ref<ProviderSupplierPreset[]>([])
const loading = ref(false)
const loadFailed = ref(false)
const savingSupplier = ref(false)
const deleting = ref(false)
const editingSupplierId = ref<number | null>(null)
const keyEditor = ref<SupplierKeyEditorTarget | null>(null)
const pendingDelete = ref<SupplierDeleteTarget | null>(null)
const showSupplierDialog = ref(false)
const keyManagerSupplier = ref<ProviderSupplierPreset | null>(null)
const searchQuery = ref('')
const platformFilter = ref('')
const pagination = reactive({ page: 1, page_size: getPersistedPageSize() })
const form = reactive<ProviderSupplierPresetInput>({ name: '', base_url: '' })
const busy = computed(() => savingSupplier.value || deleting.value)
const actionsLocked = computed(() => busy.value || !!keyEditor.value || !!pendingDelete.value)

// columns follows the active locale and gives the supplier list its stable table schema.
const columns = computed<Column[]>(() => [
  { key: 'name', label: t('admin.providers.supplierPresets.name'), width: '150px' },
  {
    key: 'base_url',
    label: t('admin.providers.supplierPresets.baseUrl'),
    width: '260px',
  },
  { key: 'platforms', label: t('admin.providers.columns.platform'), width: '170px' },
  {
    key: 'key_count',
    label: t('admin.providers.supplierPresets.keyCount'),
    width: '100px',
    class: 'text-center',
  },
  { key: 'actions', label: t('common.actions'), width: '250px' },
])

// platformFilterOptions reflects the distinct platforms currently represented by saved keys.
const platformFilterOptions = computed<FilterOption[]>(() => [
  { value: '', label: t('admin.providers.allPlatforms') },
  ...Array.from(new Set(presets.value.flatMap((preset) => preset.keys.map((key) => key.platform))))
    .sort((left, right) => platformLabel(left).localeCompare(platformLabel(right)))
    .map((platform) => ({ value: platform, label: platformLabel(platform) })),
])

// selectedPlatformLabel names the active platform in the collapsed filter field.
const selectedPlatformLabel = computed(
  () =>
    platformFilterOptions.value.find((option) => option.value === platformFilter.value)?.label ??
    '',
)

// activeFilterCount lets the shared filter trigger show its current platform condition.
const activeFilterCount = computed(() => Number(Boolean(platformFilter.value)))

// filteredPresets applies the local name, URL, key-name, and platform conditions.
const filteredPresets = computed(() => {
  const query = searchQuery.value.trim().toLocaleLowerCase()
  return presets.value.filter((preset) => {
    const matchesPlatform =
      !platformFilter.value || preset.keys.some((key) => key.platform === platformFilter.value)
    if (!matchesPlatform) return false
    if (!query) return true
    const searchableText = [
      preset.name,
      preset.base_url,
      ...preset.keys.flatMap((key) => [key.name, platformLabel(key.platform)]),
    ]
      .join(' ')
      .toLocaleLowerCase()
    return searchableText.includes(query)
  })
})

// paginatedPresets supplies only the filtered rows on the current page.
const paginatedPresets = computed(() => {
  const start = (pagination.page - 1) * pagination.page_size
  return filteredPresets.value.slice(start, start + pagination.page_size)
})

// changePageSize resets navigation after the user changes the displayed row count.
const changePageSize = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
}

// Search and platform changes return to the first page of the matching result set.
watch([searchQuery, platformFilter], () => {
  pagination.page = 1
})

// Clamp the active page after deletion or filtering removes its final rows.
watch(
  () => filteredPresets.value.length,
  (total) => {
    const lastPage = Math.max(1, Math.ceil(total / pagination.page_size))
    if (pagination.page > lastPage) pagination.page = lastPage
  },
)

// load refreshes supplier metadata and usage without retrieving saved secret values.
// It surfaces failures to administrators and leaves the current rows available for another refresh.
const load = async () => {
  if (loading.value) return
  loading.value = true
  loadFailed.value = false
  try {
    presets.value = await adminAPI.providers.listSupplierPresets()
  } catch (error) {
    loadFailed.value = true
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.loadFailed')),
    )
  } finally {
    loading.value = false
  }
}

// resetSupplierForm returns the shared fields to a new supplier draft.
const resetSupplierForm = () => {
  editingSupplierId.value = null
  form.name = ''
  form.base_url = ''
}

// openNewSupplier resets the draft before showing the standalone creation dialog.
const openNewSupplier = () => {
  if (actionsLocked.value || busy.value || loading.value || loadFailed.value) return
  resetSupplierForm()
  showSupplierDialog.value = true
}

// closeSupplierDialog closes the form and discards only its unsaved supplier fields.
const closeSupplierDialog = () => {
  showSupplierDialog.value = false
  resetSupplierForm()
}

// editSupplier copies name and address into the shared form, opening a dialog in table mode.
const editSupplier = (preset: ProviderSupplierPreset) => {
  if (actionsLocked.value) return
  editingSupplierId.value = preset.id
  form.name = preset.name
  form.base_url = preset.base_url
  if (props.layout === 'table') showSupplierDialog.value = true
}

// openKeyManager selects one supplier for standalone key editing and clears stale drafts.
const openKeyManager = (supplier: ProviderSupplierPreset) => {
  if (actionsLocked.value) return
  keyEditor.value = null
  keyManagerSupplier.value = supplier
}

// closeKeyManager closes the key dialog and discards unsaved key text.
const closeKeyManager = () => {
  keyManagerSupplier.value = null
  keyEditor.value = null
}

// supplierPlatforms returns each platform once for both table badges and filtering.
const supplierPlatforms = (supplier: ProviderSupplierPreset): ProviderPlatform[] =>
  Array.from(new Set(supplier.keys.map((key) => key.platform))).sort((left, right) =>
    platformLabel(left).localeCompare(platformLabel(right)),
  )

// saveSupplier submits trimmed metadata and replaces the matching list row with the server response.
// New embedded suppliers continue into key entry, address edits reload usage, and failures retain editable fields for correction.
const saveSupplier = async () => {
  if (actionsLocked.value || loading.value || loadFailed.value) return
  savingSupplier.value = true
  const existingId = editingSupplierId.value
  const payload = { name: form.name.trim(), base_url: form.base_url.trim() }
  try {
    const saved = existingId
      ? await adminAPI.providers.updateSupplierPreset(existingId, payload)
      : await adminAPI.providers.createSupplierPreset(payload)
    const index = presets.value.findIndex((preset) => preset.id === saved.id)
    if (index < 0) presets.value.unshift(saved)
    else presets.value[index] = saved
    if (keyManagerSupplier.value?.id === saved.id) keyManagerSupplier.value = saved
    if (existingId) {
      await load()
      if (keyManagerSupplier.value?.id === saved.id) {
        keyManagerSupplier.value = presets.value.find((preset) => preset.id === saved.id) ?? null
      }
    }
    if (props.layout === 'table') showSupplierDialog.value = false
    if (!existingId) {
      pagination.page = 1
      if (props.layout === 'cards') keyEditor.value = { supplierId: saved.id }
    }
    resetSupplierForm()
    emit('changed')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.saveFailed')),
    )
  } finally {
    savingSupplier.value = false
  }
}

// applySavedKeys merges key-write metadata and reloads provider usage for the changed supplier.
// The reload refreshes status after additions or rotations and rebinds the open key dialog to current supplier data.
const applySavedKeys = async (supplier: ProviderSupplierPreset, keys: ProviderSupplierKey[]) => {
  const supplierId = supplier.id
  const byId = new Map((supplier.keys ?? []).map((key) => [key.id, key]))
  for (const key of keys) byId.set(key.id, key)
  supplier.keys = Array.from(byId.values()).sort((left, right) =>
    left.name.localeCompare(right.name),
  )
  keyEditor.value = null
  emit('changed')
  await load()
  if (keyManagerSupplier.value?.id === supplierId) {
    keyManagerSupplier.value = presets.value.find((preset) => preset.id === supplierId) ?? null
  }
}

// remove applies the confirmed scope after the server acknowledges deletion.
// A failed request keeps the confirmation open, with the list left available.
const remove = async () => {
  const target = pendingDelete.value
  if (!target || busy.value) return
  deleting.value = true
  const { supplier, key } = target
  try {
    if (key) {
      await adminAPI.providers.deleteSupplierKey(supplier.id, key.id)
      supplier.keys = supplier.keys.filter((item) => item.id !== key.id)
    } else {
      await adminAPI.providers.deleteSupplierPreset(supplier.id)
      presets.value = presets.value.filter((item) => item.id !== supplier.id)
      if (keyManagerSupplier.value?.id === supplier.id) closeKeyManager()
      if (editingSupplierId.value === supplier.id) closeSupplierDialog()
    }
    pendingDelete.value = null
    emit('changed')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.deleteFailed')),
    )
  } finally {
    deleting.value = false
  }
}

watch(
  () => props.visible,
  (visible) => {
    if (visible) {
      void load()
      // The shared loader records failure for retry in the key editor. The
      // supplier list can still display the stored protocol IDs as labels.
      void loadProtocolCatalog().catch(() => {})
    } else {
      resetSupplierForm()
      showSupplierDialog.value = false
      keyManagerSupplier.value = null
      keyEditor.value = null
      pendingDelete.value = null
    }
  },
  { immediate: true },
)
</script>
