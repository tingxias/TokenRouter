<!-- ProviderSupplierPresetsView.vue renders the administrator supplier table and its dialogs. -->
<template>
  <AppLayout>
    <ProviderSupplierPresetsPanel layout="table" />
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import ProviderSupplierPresetsPanel from '@/components/admin/providers/ProviderSupplierPresetsPanel.vue'
</script>
