<!-- ProviderSupplierPresetsModal.vue wraps the supplier maintenance panel for legacy dialog callers. -->
<template>
  <BaseDialog
    :show="show"
    :title="t('admin.providers.supplierPresets.title')"
    width="wide"
    @close="close"
  >
    <ProviderSupplierPresetsPanel :visible="show" @changed="emit('changed')" />
  </BaseDialog>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ProviderSupplierPresetsPanel from '@/components/admin/providers/ProviderSupplierPresetsPanel.vue'

interface Props {
  show: boolean
}

const emit = defineEmits<{
  close: []
  changed: []
}>()
defineProps<Props>()
const { t } = useI18n()

const close = () => {
  emit('close')
}
</script>
