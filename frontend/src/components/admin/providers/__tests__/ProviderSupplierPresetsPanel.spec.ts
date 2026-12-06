import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { ProviderSupplierPreset } from '@/api/admin/providers.types'
import ProviderSupplierPresetsPanel from '../ProviderSupplierPresetsPanel.vue'

// ProviderSupplierPresetsPanel.spec.ts verifies supplier filtering, dialog mutations, and per-key usage labels in both layouts.
// Its API fixtures expose saved metadata so tests distinguish matching providers, known-unused keys, and unavailable usage.

// Supplier API mocks expose the list and write requests made by the mounted panel.
const {
  listSupplierPresets,
  createSupplierPreset,
  updateSupplierPreset,
  deleteSupplierPreset,
  deleteSupplierKey,
  addSupplierKeys,
  updateSupplierKey,
  showError,
} = vi.hoisted(() => ({
  listSupplierPresets: vi.fn(),
  createSupplierPreset: vi.fn(),
  updateSupplierPreset: vi.fn(),
  deleteSupplierPreset: vi.fn(),
  deleteSupplierKey: vi.fn(),
  addSupplierKeys: vi.fn(),
  updateSupplierKey: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    providers: {
      listSupplierPresets,
      createSupplierPreset,
      updateSupplierPreset,
      deleteSupplierPreset,
      deleteSupplierKey,
      addSupplierKeys,
      updateSupplierKey,
    },
  },
}))

vi.mock('@/api/admin/protocolCapabilities', () => ({
  loadProtocolCatalog: vi.fn().mockResolvedValue({}),
  protocolName: (protocol: string) => protocol,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError }),
}))

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key }),
}))

// Filter and table stubs expose the parent-owned values without reimplementing their shared interactions.
const stubs = {
  TablePageLayout: {
    template: '<div><slot name="filters" /><slot name="table" /></div>',
  },
  SearchInput: {
    props: ['modelValue', 'placeholder'],
    emits: ['update:modelValue'],
    template:
      '<input data-testid="supplier-search" :value="modelValue" :placeholder="placeholder" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
  FilterDropdown: {
    props: ['activeCount'],
    emits: ['reset'],
    template:
      '<div><slot /><button data-testid="filter-reset" @click="$emit(\'reset\')">Reset</button></div>',
  },
  FilterField: { template: '<div><slot /></div>' },
  FilterOptions: {
    props: ['modelValue', 'options'],
    emits: ['update:modelValue'],
    template:
      '<select data-testid="platform-filter" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>',
  },
  DataTable: {
    props: ['data', 'loading'],
    template: `
      <div data-testid="supplier-table">
        <div
          v-for="row in data"
          :key="row.id"
          data-testid="supplier-row"
          :data-supplier-name="row.name"
        >
          <slot name="cell-name" :row="row" :value="row.name" />
          <slot name="cell-base_url" :row="row" :value="row.base_url" />
          <slot name="cell-platforms" :row="row" :value="row.platforms" />
          <slot name="cell-key_count" :row="row" :value="row.keys.length" />
          <slot name="cell-actions" :row="row" :value="row.actions" />
        </div>
        <slot v-if="!loading && data.length === 0" name="empty" />
      </div>
    `,
  },
  BaseDialog: {
    props: ['show', 'title'],
    template: '<div v-if="show" data-testid="dialog"><slot /><slot name="footer" /></div>',
  },
  ConfirmDialog: true,
  SupplierKeyEditor: {
    emits: ['saved'],
    template: `<button data-testid="save-supplier-key" @click="$emit('saved', [{ id: 99, name: 'Added', platform: 'openai', protocol: 'openai_responses' }])">Save</button>`,
  },
  Icon: true,
}

// supplier returns one saved row with a named platform-specific key and unknown usage state.
const supplier = (
  id: number,
  name: string,
  platform: 'openai' | 'anthropic',
): ProviderSupplierPreset => ({
  id,
  name,
  base_url: `https://${name.toLowerCase()}.example.test/v1`,
  keys: [
    {
      id: id * 10,
      name: platform === 'openai' ? 'Codex' : 'Claude',
      platform,
      protocol: platform === 'openai' ? 'openai_responses' : 'anthropic_messages',
      providers: null,
    },
  ],
  created_at: '2026-12-04T00:00:00Z',
  updated_at: '2026-12-04T00:00:00Z',
})

// mountPanel loads the requested layout with shared filter widgets replaced by observable stubs.
const mountPanel = (layout: 'cards' | 'table' = 'table') =>
  mount(ProviderSupplierPresetsPanel, {
    props: { layout },
    global: { stubs },
  })

enableAutoUnmount(afterEach)

describe('供应商维护列表', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listSupplierPresets.mockResolvedValue([
      supplier(1, 'Alpha', 'openai'),
      supplier(2, 'Beta', 'anthropic'),
      {
        id: 3,
        name: 'Empty',
        base_url: 'https://empty.example.test/v1',
        keys: [],
        created_at: '2026-12-04T00:00:00Z',
        updated_at: '2026-12-04T00:00:00Z',
      },
    ])
  })

  // Search and platform filters narrow rows using saved names, addresses, and key metadata.
  // Reset clears the platform condition while preserving the loaded supplier set for the next search.
  it('按供应商或 Key 名称搜索，并按平台筛选后可清空筛选', async () => {
    const wrapper = mountPanel()
    await flushPromises()
    expect(wrapper.findAll('[data-testid="supplier-row"]')).toHaveLength(3)

    await wrapper.get('[data-testid="supplier-search"]').setValue('claude')
    expect(
      wrapper
        .findAll('[data-testid="supplier-row"]')
        .map((row) => row.attributes('data-supplier-name')),
    ).toEqual(['Beta'])

    await wrapper.get('[data-testid="supplier-search"]').setValue('')
    await wrapper.get('[data-testid="platform-filter"]').setValue('openai')
    expect(
      wrapper
        .findAll('[data-testid="supplier-row"]')
        .map((row) => row.attributes('data-supplier-name')),
    ).toEqual(['Alpha'])

    await wrapper.get('[data-testid="filter-reset"]').trigger('click')
    expect(wrapper.findAll('[data-testid="supplier-row"]')).toHaveLength(3)
  })

  // The add-supplier dialog collects shared name and URL values, then displays the successful response in the table.
  // The test checks the exact request body and confirms the newly saved supplier appears in the loaded rows.
  it('从新增供应商弹窗保存后刷新列表行', async () => {
    const saved = supplier(4, 'Gamma', 'openai')
    createSupplierPreset.mockResolvedValue(saved)
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('button.btn-primary').trigger('click')
    await wrapper.get('#supplier-preset-dialog-name').setValue('Gamma')
    await wrapper.get('#supplier-preset-dialog-base-url').setValue('https://gamma.example.test/v1')
    await wrapper.get('#supplier-preset-dialog-form').trigger('submit')
    await flushPromises()

    expect(createSupplierPreset).toHaveBeenCalledWith({
      name: 'Gamma',
      base_url: 'https://gamma.example.test/v1',
    })
    expect(
      wrapper
        .findAll('[data-testid="supplier-row"]')
        .map((row) => row.attributes('data-supplier-name')),
    ).toContain('Gamma')
  })

  // Card rows distinguish matching, known-unused, and unknown supplier keys with separate visible labels.
  // Matching provider names appear beside the used label so administrators can identify every current reference.
  it('在卡片布局显示 Key 使用状态和提供商名称', async () => {
    const used = supplier(1, 'Alpha', 'openai')
    used.keys[0].providers = [
      { id: 11, name: 'Provider A' },
      { id: 12, name: 'Provider B' },
    ]
    const unused = supplier(2, 'Beta', 'anthropic')
    unused.keys[0].providers = []
    const unknown = supplier(3, 'Gamma', 'openai')
    unknown.keys[0].providers = null
    listSupplierPresets.mockResolvedValue([used, unused, unknown])

    const wrapper = mountPanel('cards')
    await flushPromises()
    const usageRows = wrapper.findAll('[data-testid="supplier-key-usage"]')

    expect(usageRows).toHaveLength(3)
    expect(usageRows[0].text()).toContain('admin.providers.supplierPresets.used')
    expect(usageRows[0].text()).toContain('Provider A')
    expect(usageRows[0].text()).toContain('Provider B')
    expect(usageRows[1].text()).toContain('admin.providers.supplierPresets.unused')
    expect(usageRows[2].text()).toContain('admin.providers.supplierPresets.usageUnknown')
  })

  // The table key manager uses the same status labels as the embedded card list.
  // This check protects the standalone maintenance route where administrators inspect and edit saved keys.
  it('在 Key 管理弹窗显示相同的使用情况', async () => {
    const used = supplier(1, 'Alpha', 'openai')
    used.keys[0].providers = [{ id: 11, name: 'Provider A' }]
    listSupplierPresets.mockResolvedValue([used])

    const wrapper = mountPanel()
    await flushPromises()
    const row = wrapper.get('[data-supplier-name="Alpha"]')
    const manageKeysButton = row
      .findAll('button')
      .find((button) => button.text() === 'admin.providers.supplierPresets.manageKeys')
    expect(manageKeysButton).toBeDefined()
    await manageKeysButton!.trigger('click')

    const usage = wrapper.get('[data-testid="supplier-key-usage"]')
    expect(usage.text()).toContain('admin.providers.supplierPresets.used')
    expect(usage.text()).toContain('Provider A')
  })

  // Saving a key reloads the supplier list so newly calculated usage appears without a manual refresh.
  // The test emits saved metadata from the editor and verifies the returned provider name replaces the unknown state.
  it('新增 Key 后重新获取提供商使用状态', async () => {
    const initial = supplier(1, 'Alpha', 'openai')
    const refreshed = supplier(1, 'Alpha', 'openai')
    refreshed.keys.push({
      id: 99,
      name: 'Added',
      platform: 'openai',
      protocol: 'openai_responses',
      providers: [{ id: 55, name: 'Provider After Save' }],
    })
    listSupplierPresets.mockResolvedValueOnce([initial]).mockResolvedValueOnce([refreshed])

    const wrapper = mountPanel('cards')
    await flushPromises()
    await wrapper.get('[data-supplier-id="1"] button.btn-primary').trigger('click')
    await wrapper.get('[data-testid="save-supplier-key"]').trigger('click')
    await flushPromises()

    expect(listSupplierPresets).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('Provider After Save')
  })
})
