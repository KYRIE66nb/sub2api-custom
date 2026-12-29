<template>
  <section class="card" :aria-label="t('enterprisePayment.rewards.title')">
    <header class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-4 py-3 dark:border-dark-700">
      <div class="min-w-0 flex-1 basis-64">
        <h2 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('enterprisePayment.rewards.title') }}</h2>
        <p class="mt-1 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('enterprisePayment.rewards.scope') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <button
          type="button"
          class="btn btn-secondary btn-sm"
          :aria-label="t('common.refresh')"
          :title="t('common.refresh')"
          :disabled="busy"
          data-testid="enterprise-reward-refresh"
          @click="load"
        >
          <Icon name="refresh" size="sm" :class="{ 'animate-spin': loading }" />
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="busy || !!loadError"
          data-testid="enterprise-reward-new"
          @click="open()"
        >
          <Icon name="plus" size="sm" class="mr-1" />{{ t('enterprisePayment.rewards.new') }}
        </button>
      </div>
    </header>
    <p v-if="loadError" role="alert" class="px-4 py-3 text-sm text-red-600 dark:text-red-400">{{ loadError }}</p>
    <p v-else-if="!items.length" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">
      {{ t(loading ? 'common.loading' : 'enterprisePayment.rewards.empty') }}
    </p>
    <ul v-else class="max-h-96 divide-y divide-gray-100 overflow-y-auto dark:divide-dark-700">
      <li
        v-for="item in items"
        :key="item.id"
        class="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-sm"
        :data-testid="`enterprise-reward-${item.id}`"
      >
        <div class="min-w-0 flex-1 basis-72 space-y-1">
          <div class="flex flex-wrap items-center gap-2">
            <strong class="break-all font-semibold text-gray-900 dark:text-white">{{ item.name }}</strong>
            <span :class="statusColors[item.status]" class="text-xs font-medium">
              {{ t(`enterprisePayment.rewards.status.${item.status}`) }}
            </span>
          </div>
          <p class="break-words text-xs text-gray-500 dark:text-gray-400">{{ schedule(item) }}</p>
          <p v-if="item.stopped_at" class="text-xs text-gray-500 dark:text-gray-400">
            {{ t('enterprisePayment.rewards.stoppedAt', { time: beijingTime(item.stopped_at) }) }}
          </p>
          <p class="break-words tabular-nums">{{ rule(item) }}</p>
          <p class="text-xs tabular-nums text-gray-500 dark:text-gray-400">
            {{ t('enterprisePayment.rewards.results', { users: amount(item.rewarded_users), amount: amount(item.net_reward) }) }}
          </p>
        </div>
        <button
          v-if="item.status === 'scheduled' || item.status === 'active'"
          type="button"
          class="btn btn-secondary btn-sm"
          :disabled="busy"
          :data-testid="`enterprise-reward-stop-${item.id}`"
          @click="open(item)"
        >
          <Icon name="ban" size="sm" class="mr-1" />
          {{ t(item.status === 'scheduled' ? 'enterprisePayment.rewards.cancelPlan' : 'enterprisePayment.rewards.stop') }}
        </button>
      </li>
    </ul>
  </section>

  <BaseDialog
    :show="dialog !== null"
    :title="dialogTitle"
    :close-on-escape="!saving"
    :show-close-button="!saving"
    @close="close"
  >
    <div class="space-y-4 text-sm">
      <p class="text-gray-600 dark:text-gray-300">{{ t('enterprisePayment.rewards.scope') }}</p>
      <div v-if="dialog === 'edit'" class="space-y-3" @input="error = ''">
        <label class="block">
          <span class="input-label">{{ t('enterprisePayment.rewards.name') }}</span>
          <input v-model.trim="draft.name" class="input" type="text" required data-testid="enterprise-reward-name" />
        </label>
        <div class="grid gap-3 sm:grid-cols-2">
          <label v-for="field in dates" :key="field" class="min-w-0">
            <span class="input-label">{{ t(`enterprisePayment.rewards.${field}`) }}</span>
            <input
              v-model="draft[field]"
              type="datetime-local"
              step="1"
              class="input w-full min-w-0"
              required
              :data-testid="`enterprise-reward-${field}`"
            />
          </label>
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('enterprisePayment.rewards.timeRule') }}</p>
        <div class="grid gap-3 sm:grid-cols-3">
          <label v-for="field in amounts" :key="field" class="flex min-w-0 flex-col justify-end">
            <span class="input-label">{{ t(`enterprisePayment.rewards.${field}`) }}</span>
            <input
              v-model.number="draft[field]"
              type="number"
              min="0.01"
              max="1000000000"
              step="0.01"
              required
              class="input w-full min-w-0 tabular-nums"
              :data-testid="`enterprise-reward-${field}`"
            />
          </label>
        </div>
      </div>
      <div v-else-if="pending" class="space-y-2 break-words border-y border-gray-200 py-4 dark:border-dark-700" data-testid="enterprise-reward-summary">
        <h4 class="font-semibold">{{ pending.name }}</h4>
        <p>{{ schedule(pending) }}</p>
        <p class="font-medium tabular-nums">{{ rule(pending) }}</p>
      </div>
      <p v-if="dialog === 'stop'" class="text-red-600 dark:text-red-400">
        {{ t(cancelling ? 'enterprisePayment.rewards.cancelNotice' : 'enterprisePayment.rewards.stopNotice') }}
      </p>
      <p v-else class="text-xs leading-5 text-amber-700 dark:text-amber-400">{{ t('enterprisePayment.rewards.refund') }}</p>
      <p v-if="error" role="alert" class="break-words text-red-600 dark:text-red-400">{{ error }}</p>
    </div>
    <template #footer>
      <button type="button" class="btn btn-secondary" :disabled="saving" @click="back">
        {{ t(dialog === 'review' ? 'common.back' : 'common.cancel') }}
      </button>
      <button v-if="dialog === 'edit'" type="button" class="btn btn-primary" data-testid="enterprise-reward-review" @click="review">
        {{ t('enterprisePayment.rewards.review') }}
      </button>
      <button
        v-else
        type="button"
        class="btn"
        :class="dialog === 'stop' ? 'btn-danger' : 'btn-primary'"
        :disabled="saving"
        data-testid="enterprise-reward-confirm"
        @click="confirm"
      >
        {{ saving ? t('common.submitting') : t(dialog === 'stop' ? 'enterprisePayment.rewards.confirmStop' : 'enterprisePayment.rewards.confirm') }}
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type { EnterpriseRewardCampaign } from '@/api/admin/payment'
import type { EnterpriseRewardPlan } from '@/types/payment'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { isStepUpCancelled, type StepUpController } from '@/composables/useStepUp'
import { useAppStore } from '@/stores'
import { extractApiErrorMessage } from '@/utils/apiError'
import { parseBeijingDateTimeLocal, toBeijingDateTimeLocal, toBeijingRfc3339 } from '@/utils/beijingDateTime'

const props = defineProps<{ stepUp: StepUpController }>()
const { t, locale } = useI18n()
const app = useAppStore()
const dates = ['starts', 'ends'] as const
const amounts = ['threshold', 'reward', 'cap'] as const
const initialDraft = () => ({ name: '', starts: '', ends: '', threshold: 1000, reward: 100, cap: 1000 })
const draft = ref(initialDraft())
const items = ref<EnterpriseRewardCampaign[]>([])
const dialog = ref<'edit' | 'review' | 'stop' | null>(null)
const pending = ref<EnterpriseRewardPlan | EnterpriseRewardCampaign | null>(null)
const loading = ref(false)
const saving = ref(false)
const busy = computed(() => loading.value || saving.value)
const loadError = ref('')
const error = ref('')
const cancelling = computed(() => pending.value && 'status' in pending.value && pending.value.status === 'scheduled')
const dialogTitle = computed(() => {
  if (dialog.value === 'edit') return t('enterprisePayment.rewards.new')
  if (dialog.value === 'review') return t('enterprisePayment.rewards.review')
  return t(cancelling.value ? 'enterprisePayment.rewards.cancelPlan' : 'enterprisePayment.rewards.stop')
})
const statusColors = {
  scheduled: 'text-blue-600 dark:text-blue-400',
  active: 'text-green-600 dark:text-green-400',
  ended: 'text-gray-500 dark:text-gray-400',
  stopped: 'text-amber-600 dark:text-amber-400',
}

const beijingTime = (value: string) => toBeijingDateTimeLocal(value).replace('T', ' ')
const amount = (value: number) => Number(value).toLocaleString(locale.value, { maximumFractionDigits: 2 })
const schedule = (plan: EnterpriseRewardPlan) => t('enterprisePayment.rewards.schedule', {
  start: beijingTime(plan.starts_at), end: beijingTime(plan.ends_at)
})
const rule = (plan: EnterpriseRewardPlan) => t('enterprisePayment.rewards.rule', {
  threshold: amount(plan.threshold), reward: amount(plan.reward), cap: amount(plan.cap)
})

async function load() {
  if (busy.value) return
  loading.value = true
  loadError.value = ''
  try {
    const { data } = await adminAPI.payment.getEnterpriseRewards()
    items.value = data.items ?? []
  } catch (e) {
    loadError.value = extractApiErrorMessage(e, t('enterprisePayment.rewards.loadError'))
  } finally {
    loading.value = false
  }
}
onMounted(load)

function open(item?: EnterpriseRewardCampaign) {
  draft.value = initialDraft()
  pending.value = item ?? null
  dialog.value = item ? 'stop' : 'edit'
  error.value = ''
}

function close() {
  if (saving.value) return
  dialog.value = null
  pending.value = null
}

function back() {
  if (dialog.value !== 'review') return close()
  pending.value = null
  dialog.value = 'edit'
  error.value = ''
}

function review() {
  const { name, starts, ends, threshold, reward, cap } = draft.value
  const start = parseBeijingDateTimeLocal(starts)
  const end = parseBeijingDateTimeLocal(ends)
  if (!name || Array.from(name).length > 80) {
    error.value = t('enterprisePayment.rewards.invalidName')
    return
  }
  if (start === null || end === null || start <= Date.now() || end <= start) {
    error.value = t('enterprisePayment.rewards.invalidTime')
    return
  }
  if (amounts.some(k => !validAmount(draft.value[k])) || cap < reward) {
    error.value = t('enterprisePayment.rewards.amountRule')
    return
  }
  const overlap = items.value.find(item => !item.stopped_at && item.status !== 'stopped'
    && start < Date.parse(item.ends_at) && end > Date.parse(item.starts_at))
  if (overlap) {
    error.value = t('enterprisePayment.rewards.overlap', { name: overlap.name })
    return
  }
  pending.value = { name, starts_at: toBeijingRfc3339(start), ends_at: toBeijingRfc3339(end), threshold, reward, cap }
  error.value = ''
  dialog.value = 'review'
}

function validAmount(value: number) {
  return Number.isFinite(value) && value > 0 && value <= 1e9 && Number(value.toFixed(2)) === value
}

async function confirm() {
  const plan = pending.value
  if (!plan || busy.value) return
  if (!('id' in plan) && Date.parse(plan.starts_at) <= Date.now()) {
    error.value = t('enterprisePayment.rewards.invalidTime')
    return
  }
  saving.value = true
  error.value = ''
  try {
    const { data } = await props.stepUp.run(() => 'id' in plan
      ? adminAPI.payment.stopEnterpriseReward(plan.id)
      : adminAPI.payment.createEnterpriseReward(plan))
    items.value = [data, ...items.value.filter(item => item.id !== data.id)]
    app.showSuccess('id' in plan ? t('enterprisePayment.rewards.stopped') : t('enterprisePayment.rewards.created'))
    dialog.value = null
    pending.value = null
  } catch (e) {
    if (!isStepUpCancelled(e)) error.value = extractApiErrorMessage(e, t('enterprisePayment.rewards.saveError'))
  } finally {
    saving.value = false
  }
}
</script>
