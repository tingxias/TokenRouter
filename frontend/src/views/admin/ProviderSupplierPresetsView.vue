<!-- ProviderSupplierPresetsView.vue renders the standalone administrator supplier maintenance page. -->
<template>
  <AppLayout>
    <section class="card w-full max-w-5xl p-4 md:p-6">
      <ProviderSupplierPresetsPanel />
    </section>
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import ProviderSupplierPresetsPanel from '@/components/admin/providers/ProviderSupplierPresetsPanel.vue'
</script>
