import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { useStepUp } from '@/composables/useStepUp'
import zh from '@/i18n/locales/zh/enterprisePayment'
import common from '@/i18n/locales/zh/common'
import EnterpriseRewardCampaigns from '../EnterpriseRewardCampaigns.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), success: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: api }))
vi.mock('@/api', async () => ({
  adminAPI: { payment: (await import('@/api/admin/payment')).adminPaymentAPI }
}))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showSuccess: api.success }) }))

const path = '/admin/payment/enterprise-rewards'
const plan = {
  name: '2027', starts_at: '2027-01-01T00:00:00+08:00', ends_at: '2027-01-04T00:00:00+08:00',
  threshold: 1000, reward: 100, cap: 1000
}
const scheduled = { ...plan, id: 3, status: 'scheduled', rewarded_users: 0, net_reward: 0 }
let wrapper: VueWrapper
let stepUp: ReturnType<typeof useStepUp>
const el = (name: string) => wrapper.get(`[data-testid="enterprise-reward-${name}"]`)

async function render(items: typeof scheduled[] = []) {
  api.get.mockResolvedValue({ data: { items } })
  stepUp = useStepUp()
  wrapper = mount(EnterpriseRewardCampaigns, {
    props: { stepUp },
    global: {
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { ...zh, ...common } } })],
      stubs: { teleport: true }
    }
  })
  await flushPromises()
}

async function edit() {
  await el('new').trigger('click')
  await el('name').setValue(' 2027 ')
  await el('starts').setValue('2027-01-01T00:00')
  await el('ends').setValue('2027-01-04T00:00')
}

beforeEach(() => {
  vi.resetAllMocks()
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-28T12:00:00Z'))
})
afterEach(() => {
  wrapper.unmount()
  vi.useRealTimers()
})

describe('EnterpriseRewardCampaigns', () => {
  it('reviews the Beijing time range and amounts, then posts only on confirmation', async () => {
    await render()
    expect(api.get).toHaveBeenCalledWith(path)
    await edit()
    await el('review').trigger('click')
    expect(wrapper.find('form').exists()).toBe(false)
    expect(el('summary').text()).toContain('2027-01-01 00:00')
    expect(el('summary').text()).toContain('不含截止时刻')
    expect(el('summary').text()).toContain('1,000')
    expect(api.post).not.toHaveBeenCalled()
    api.post.mockResolvedValue({ data: scheduled })
    await el('confirm').trigger('click')
    await flushPromises()
    expect(api.post).toHaveBeenCalledWith(path, plan)
    expect(el('3').text()).toContain('待开始')
  })

  it('rejects invalid ranges, backdating, overlapping plans, invalid prices and caps', async () => {
    await render([{ ...scheduled, name: '已排期' }])
    await edit()
    await el('review').trigger('click')
    expect(wrapper.get('[role="alert"]').text()).toContain('已排期')
    for (const start of ['2025-12-31T00:00', '2027-01-04T00:00']) {
      await el('starts').setValue(start)
      await el('review').trigger('click')
      expect(wrapper.get('[role="alert"]').text()).toContain('时间')
    }
    await el('starts').setValue('2026-12-31T00:00')
    await el('ends').setValue('2027-01-01T00:00')
    for (const [field, invalid, valid] of [
      ['threshold', '0', '1000'], ['threshold', '1000000001', '1000'],
      ['reward', '0.122', '100'], ['cap', '99.99', '1000']
    ]) {
      await el(field).setValue(invalid)
      await el('review').trigger('click')
      expect(wrapper.get('[role="alert"]').text()).toContain('金额')
      await el(field).setValue(valid)
    }
    await el('review').trigger('click')
    expect(el('summary').text()).toContain('2026-12-31')
    vi.setSystemTime(new Date('2026-12-31T00:00:00+08:00'))
    await el('confirm').trigger('click')
    expect(wrapper.get('[role="alert"]').text()).toContain('时间')
    expect(api.post).not.toHaveBeenCalled()
  })

  it('handles active rewards, displays net credit and gates stopping on step-up', async () => {
    await render([{ ...scheduled, status: 'active', rewarded_users: 2, net_reward: 250 }])
    expect(el('3').text()).toContain('2 家')
    expect(el('3').text()).toContain('250 USD')
    await el('stop-3').trigger('click')
    expect(wrapper.text()).toContain('已发赠金保留')
    expect(api.post).not.toHaveBeenCalled()
    api.post.mockRejectedValueOnce({ reason: 'STEP_UP_REQUIRED' }).mockResolvedValue({
      data: { ...scheduled, status: 'stopped', stopped_at: '2026-12-31T16:50:00Z' }
    })
    await el('confirm').trigger('click')
    await flushPromises()
    expect(stepUp.visible.value).toBe(true)
    expect(el('confirm').attributes('disabled')).toBeDefined()
    stepUp.onVerified()
    await flushPromises()
    expect(api.post).toHaveBeenLastCalledWith(path + '/3/stop')
    expect(el('3').text()).toContain('2027-01-01 00:50')
    expect(wrapper.find('[data-testid="enterprise-reward-stop-3"]').exists()).toBe(false)
  })

  it('keeps stopped and ended campaigns read-only; cancellation requires confirmation', async () => {
    await render([scheduled, { ...scheduled, id: 4, status: 'ended' }, { ...scheduled, id: 5, status: 'stopped' }])
    expect(wrapper.findAll('[data-testid^="enterprise-reward-stop-"]')).toHaveLength(1)
    await el('stop-3').trigger('click')
    expect(wrapper.text()).toContain('取消后该计划不会生效')
    await wrapper.get('.modal-footer button').trigger('click')
    expect(api.post).not.toHaveBeenCalled()
  })

  it('allows load retry and reports server rejection without adding a phantom campaign', async () => {
    api.get.mockRejectedValueOnce({ message: 'network unavailable' })
    await render()
    expect(wrapper.text()).toContain('network unavailable')
    expect(el('new').attributes('disabled')).toBeDefined()
    await el('refresh').trigger('click')
    await flushPromises()
    await edit()
    await el('review').trigger('click')
    api.post.mockRejectedValueOnce({ message: 'campaign conflict' })
    await el('confirm').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('campaign conflict')
    expect(api.success).not.toHaveBeenCalled()
    expect(wrapper.find('li').exists()).toBe(false)
  })
})
