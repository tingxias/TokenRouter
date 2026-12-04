import { useProtocolCatalogFixture } from '@/__tests__/helpers/protocolCatalog'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SupplierKeyEditor from '../SupplierKeyEditor.vue'

// SupplierKeyEditor.spec.ts verifies that choosing a platform supplies the required backend
// protocol automatically while the visible editor asks only for the platform.

// Key write mocks capture the normalized payload submitted after platform selection.
const { addSupplierKeys, updateSupplierKey } = vi.hoisted(() => ({
  addSupplierKeys: vi.fn(),
  updateSupplierKey: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    providers: {
      addSupplierKeys,
      updateSupplierKey,
    },
  },
}))

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key }),
}))

// SelectStub exposes the available platform options as a native select control.
const SelectStub = {
  props: ['modelValue', 'options', 'disabled'],
  emits: ['update:modelValue'],
  template:
    '<select :value="modelValue ?? \'\'" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.value)"><option value="">Choose</option><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>',
}

useProtocolCatalogFixture()

describe('供应商 API Key 平台选择', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  // The editor exposes a single platform picker and stores the catalog's first native protocol.
  it('只显示平台选择，并将平台默认协议提交到 API', async () => {
    addSupplierKeys.mockResolvedValue([
      {
        id: 8,
        name: 'Codex',
        platform: 'openai',
        protocol: 'openai_responses',
      },
    ])
    const wrapper = mount(SupplierKeyEditor, {
      props: { supplierId: 17 },
      global: { stubs: { Select: SelectStub } },
    })

    expect(wrapper.findAll('select')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('supplierPresets.protocol')
    await wrapper.get('input[id^="supplier-key-name-"]').setValue('Codex')
    await wrapper.get('input[type="password"]').setValue('test-openai-key')
    await wrapper.get('select').setValue('openai')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(addSupplierKeys).toHaveBeenCalledWith(17, [
      {
        name: 'Codex',
        platform: 'openai',
        protocol: 'openai_responses',
        api_key: 'test-openai-key',
      },
    ])
  })
})
