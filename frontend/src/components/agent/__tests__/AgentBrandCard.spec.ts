import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AgentBrandCard from '../AgentBrandCard.vue'

const { getBrand, setBrand, showError, showSuccess } = vi.hoisted(() => ({
  getBrand: vi.fn(),
  setBrand: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/agent', () => ({ getBrand, setBrand }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

const saved = { site_name: '代理站', site_logo: 'data:image/png;base64,AA==', announcement_title: '标题', announcement_content: '内容' }

async function mountCard(props = { domain: 'shop.example.com', disabled: false }) {
  getBrand.mockResolvedValue({ ...saved })
  const wrapper = mount(AgentBrandCard, { props })
  await flushPromises()
  return wrapper
}

describe('AgentBrandCard', () => {
  beforeEach(() => vi.clearAllMocks())

  it('显示已保存的品牌，修改后一起提交', async () => {
    const wrapper = await mountCard()
    expect(wrapper.get('img').attributes('src')).toBe(saved.site_logo)
    expect(wrapper.text()).not.toContain('agent.brand.noDomain')

    setBrand.mockResolvedValue(undefined)
    await wrapper.get('#agent-site-name').setValue('新站名')
    await wrapper.get('#agent-announcement-content').setValue('**新内容**')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(setBrand).toHaveBeenCalledWith({ ...saved, site_name: '新站名', announcement_content: '**新内容**' })
    expect(showSuccess).toHaveBeenCalledWith('agent.brand.saved')
  })

  it('保存失败时提示错误并保留已填内容', async () => {
    const wrapper = await mountCard()
    setBrand.mockRejectedValue(new Error('boom'))
    await wrapper.get('#agent-site-name').setValue('新站名')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(showError).toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    expect((wrapper.get('#agent-site-name').element as HTMLInputElement).value).toBe('新站名')
  })

  it('没绑域名时提醒，停用后不能修改', async () => {
    const wrapper = await mountCard({ domain: '', disabled: true })
    expect(wrapper.text()).toContain('agent.brand.noDomain')
    expect(wrapper.get('fieldset').attributes('disabled')).toBeDefined()
  })
})
