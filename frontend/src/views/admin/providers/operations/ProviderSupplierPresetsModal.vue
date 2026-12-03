<template>
  <BaseDialog
    :show="show"
    :title="t('admin.providers.supplierPresets.title')"
    width="wide"
    @close="close"
  >
    <div class="space-y-5">
      <form
        :inert="saving || deleting"
        class="grid gap-3 rounded-control border border-gray-200 p-4 dark:border-dark-600 md:grid-cols-[1fr_1fr_2fr_auto]"
        @submit.prevent="save"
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
          <label for="supplier-preset-platform" class="input-label">{{
            t('admin.providers.supplierPresets.platform')
          }}</label>
          <Select
            id="supplier-preset-platform"
            v-model="form.platform"
            :options="platformOptions"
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
          <button type="submit" class="btn btn-primary" :disabled="saving">
            {{ editingId ? t('common.save') : t('common.add') }}
          </button>
          <button v-if="editingId" type="button" class="btn btn-secondary" @click="resetForm">
            {{ t('common.cancel') }}
          </button>
        </div>
      </form>

      <p class="input-hint">{{ t('admin.providers.supplierPresets.hint') }}</p>

      <div v-if="loading" class="py-8 text-center text-sm text-gray-500">{{
        t('common.loading')
      }}</div>
      <div v-else-if="presets.length === 0" class="py-8 text-center text-sm text-gray-500">
        {{ t('admin.providers.supplierPresets.empty') }}
      </div>
      <div v-else class="divide-y divide-gray-100 dark:divide-dark-700">
        <div
          v-for="preset in presets"
          :key="preset.id"
          class="flex flex-wrap items-center gap-3 py-3"
        >
          <div class="min-w-0 flex-1">
            <div class="font-medium text-gray-900 dark:text-gray-100">{{ preset.name }}</div>
            <div class="truncate font-mono text-xs text-gray-500"
              >{{ platformLabel(preset.platform) }} · {{ preset.base_url }}</div
            >
          </div>
          <button
            type="button"
            class="btn btn-secondary"
            :disabled="saving || deleting"
            @click="edit(preset)"
            >{{ t('common.edit') }}</button
          >
          <button
            type="button"
            class="btn btn-secondary text-red-600"
            :disabled="saving || deleting"
            @click="pendingDelete = preset"
          >
            {{ t('common.delete') }}
          </button>
        </div>
      </div>
    </div>
  </BaseDialog>

  <ConfirmDialog
    :show="pendingDelete !== null"
    :title="t('admin.providers.supplierPresets.deleteTitle')"
    :message="t('admin.providers.supplierPresets.deleteConfirm', { name: pendingDelete?.name })"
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
import type {
  ProviderPlatform,
  ProviderSupplierPreset,
  ProviderSupplierPresetInput,
} from '@/api/admin/providers.types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import { Z_INDEX } from '@/constants/overlay'
import { extractApiErrorMessage } from '@/utils/apiError'
import { platformLabel } from '@/utils/platformColors'
import { useAppStore } from '@/stores/app'

// ProviderSupplierPresetsModal.vue manages reusable public provider connection
// details. API Keys are excluded from preset forms and API payloads.

// Props controls modal visibility.
interface Props {
  show: boolean // Parent-controlled dialog visibility.
}

// Emits reports dismissal and successful changes to the provider page.
const emit = defineEmits<{
  close: []
  changed: []
}>()
const props = defineProps<Props>()
const { t } = useI18n()
const appStore = useAppStore()
const presets = ref<ProviderSupplierPreset[]>([])
const loading = ref(false)
const saving = ref(false)
const deleting = ref(false)
const editingId = ref<number | null>(null)
const pendingDelete = ref<ProviderSupplierPreset | null>(null)
const form = reactive<ProviderSupplierPresetInput>({
  name: '',
  platform: 'openai',
  base_url: '',
})

// platformOptions limits saved suppliers to platforms with API Key support.
const platformOptions = computed(() =>
  (
    [
      'anthropic',
      'openai',
      'gemini',
      'grok',
      'kimi',
      'zhipu',
      'deepseek',
      'jev',
      'opencode',
    ] as ProviderPlatform[]
  ).map((platform) => ({ value: platform, label: platformLabel(platform) })),
)

// load refreshes the public supplier list when the modal becomes visible.
const load = async () => {
  loading.value = true
  try {
    presets.value = await adminAPI.providers.listSupplierPresets()
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.loadFailed')),
    )
  } finally {
    loading.value = false
  }
}

// resetForm returns the editor to a new-preset draft.
const resetForm = () => {
  editingId.value = null
  form.name = ''
  form.platform = 'openai'
  form.base_url = ''
}

// edit copies public preset fields into the editor.
const edit = (preset: ProviderSupplierPreset) => {
  editingId.value = preset.id
  form.name = preset.name
  form.platform = preset.platform
  form.base_url = preset.base_url
}

// save creates or updates a supplier, then refreshes the visible list.
const save = async () => {
  if (saving.value || deleting.value) return
  saving.value = true
  try {
    const payload = {
      name: form.name.trim(),
      platform: form.platform,
      base_url: form.base_url.trim(),
    }
    if (editingId.value) {
      await adminAPI.providers.updateSupplierPreset(editingId.value, payload)
    } else {
      await adminAPI.providers.createSupplierPreset(payload)
    }
    resetForm()
    await load()
    emit('changed')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.saveFailed')),
    )
  } finally {
    saving.value = false
  }
}

// remove deletes the confirmed preset and refreshes provider form choices.
const remove = async () => {
  if (!pendingDelete.value || saving.value || deleting.value) return
  deleting.value = true
  try {
    const deletedId = pendingDelete.value.id
    await adminAPI.providers.deleteSupplierPreset(deletedId)
    pendingDelete.value = null
    if (editingId.value === deletedId) resetForm()
    await load()
    emit('changed')
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.providers.supplierPresets.deleteFailed')),
    )
  } finally {
    deleting.value = false
  }
}

// close emits the parent-owned dismissal event.
const close = () => {
  if (!saving.value && !deleting.value && !pendingDelete.value) emit('close')
}

watch(
  () => props.show,
  (visible) => {
    if (visible) void load()
    else {
      resetForm()
      pendingDelete.value = null
    }
  },
)
</script>
