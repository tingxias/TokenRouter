<template>
  <div class="space-y-5">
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
              <p class="text-xs text-gray-500"
                >{{ platformLabel(key.platform) }} · {{ protocolName(key.protocol) }}</p
              >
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
  ProviderSupplierKey,
  ProviderSupplierPreset,
  ProviderSupplierPresetInput,
} from '@/api/admin/providers.types'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { Z_INDEX } from '@/constants/overlay'
import { extractApiErrorMessage } from '@/utils/apiError'
import { platformLabel } from '@/utils/platformColors'
import { useAppStore } from '@/stores/app'
import SupplierKeyEditor from './SupplierKeyEditor.vue'

// ProviderSupplierPresetsPanel.vue manages supplier names and shared endpoints
// alongside the named keys available for provider creation. The panel handles
// key metadata, while the nested editor owns unsaved key text and emits the
// stored display metadata after its request succeeds.

// Props allows a modal consumer to load only while visible.
interface Props {
  // A standalone supplier page loads at mount through the default true value.
  visible?: boolean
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

const props = withDefaults(defineProps<Props>(), { visible: true })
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
const form = reactive<ProviderSupplierPresetInput>({ name: '', base_url: '' })
const busy = computed(() => savingSupplier.value || deleting.value)
const actionsLocked = computed(() => busy.value || !!keyEditor.value || !!pendingDelete.value)

// load refreshes suppliers without retrieving saved secret values. A failed
// load keeps the error state visible so an administrator can retry the request.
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

// editSupplier copies name and address into the shared supplier form.
const editSupplier = (preset: ProviderSupplierPreset) => {
  editingSupplierId.value = preset.id
  form.name = preset.name
  form.base_url = preset.base_url
}

// saveSupplier replaces the supplier metadata with the server response. A new
// supplier opens its key editor directly, and a failed request retains both
// fields so the administrator can correct them or retry.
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
    if (!existingId) keyEditor.value = { supplierId: saved.id }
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

// applySavedKeys merges write metadata by ID. Additions and renames appear
// together in display order, and the successful editor closes with its draft.
const applySavedKeys = (supplier: ProviderSupplierPreset, keys: ProviderSupplierKey[]) => {
  const byId = new Map((supplier.keys ?? []).map((key) => [key.id, key]))
  for (const key of keys) byId.set(key.id, key)
  supplier.keys = Array.from(byId.values()).sort((left, right) =>
    left.name.localeCompare(right.name),
  )
  keyEditor.value = null
  emit('changed')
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
      if (editingSupplierId.value === supplier.id) resetSupplierForm()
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
      keyEditor.value = null
      pendingDelete.value = null
    }
  },
  { immediate: true },
)
</script>
