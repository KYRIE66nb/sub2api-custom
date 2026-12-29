<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminGroupBuyAPI } from '@/api/groupBuy'
import type { GiftSchedule } from '@/types/groupBuy'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import { extractApiErrorMessage } from '@/utils/apiError'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { exactDate, usd } from './model'

const emit = defineEmits<{ issued: [] }>()
const { t } = useI18n()
const stepUp = useStepUp()
const items = ref<GiftSchedule[]>([]), total = ref(0), page = ref(1)
const loading = ref(false), cancelling = ref(false)
const error = ref(''), cancelError = ref('')
const selected = ref<GiftSchedule | null>(null)
const pending = (row: GiftSchedule) => !row.cancelled_at && !row.issued_at
let generation = 0, alive = true
let timer: ReturnType<typeof setInterval>

async function refresh(nextPage = page.value) {
  const request = ++generation
  loading.value = true
  try {
    const result = await adminGroupBuyAPI.giftSchedules(nextPage)
    if (request !== generation || !alive) return
    if (result.items.some(x => x.issued_at && items.value.some(previous => previous.id === x.id && pending(previous)))) emit('issued')
    items.value = result.items
    page.value = nextPage
    total.value = result.total
    error.value = ''
  } catch (err) {
    if (request === generation && alive) error.value = extractApiErrorMessage(err, t('groupBuy.gifts.loadFailed'))
  } finally {
    if (request === generation && alive) loading.value = false
  }
}

async function cancel() {
  if (cancelling.value || !selected.value) return
  const id = selected.value.id
  cancelling.value = true
  cancelError.value = ''
  try {
    await stepUp.run(() => adminGroupBuyAPI.cancelGiftSchedule(id))
    if (!alive) return
    selected.value = null
    await refresh()
  } catch (err) {
    if (!alive || isStepUpCancelled(err)) return
    cancelError.value = isStepUpBlocked(err)
      ? t(stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN' ? 'stepUp.adminApiKeyForbidden' : 'stepUp.notEnabled')
      : extractApiErrorMessage(err, t('groupBuy.gifts.cancelFailed'))
    await refresh()
  } finally {
    if (alive) cancelling.value = false
  }
}

onMounted(() => {
  void refresh()
  timer = setInterval(() => {
    if (!document.hidden && !selected.value && !loading.value && items.value.some(pending)) void refresh()
  }, 30000)
})
onBeforeUnmount(() => { alive = false; clearInterval(timer); stepUp.onCancel() })
defineExpose({ refresh })
</script>

<template>
  <section v-if="items.length || error" class="gb-panel space-y-3 p-4 sm:p-5">
    <div class="flex items-center justify-between gap-2">
      <h2 class="text-base font-semibold">{{ t('groupBuy.gifts.scheduleTitle') }}</h2>
      <button class="btn btn-secondary p-2" :aria-label="t('groupBuy.gifts.refresh')" :title="t('groupBuy.gifts.refresh')" :disabled="loading" @click="refresh()">
        <Icon name="refresh" class="h-4 w-4" />
      </button>
    </div>
    <p v-if="error" role="alert" class="text-xs text-red-600">{{ error }}</p>
    <div class="gift-schedules overflow-x-auto">
      <table class="gb-table w-full text-left text-xs">
        <thead>
          <tr>
            <th>{{ t('groupBuy.gifts.thName') }}</th>
            <th>{{ t('groupBuy.gifts.cutoffAt') }}</th>
            <th>{{ t('groupBuy.gifts.sendAt') }}</th>
            <th>{{ t('groupBuy.gifts.scheduleCounts') }}</th>
            <th>{{ t('groupBuy.gifts.scheduleState') }}</th>
            <th>{{ t('common.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in items" :key="row.id">
            <td>
              <strong class="break-all">#{{ row.id }} {{ row.name }}</strong>
              <p class="mt-1 text-gray-500">{{ row.group_name }} · {{ usd(Number(row.quota_usd)) }} · {{ row.valid_days }} {{ t('groupBuy.gifts.daysUnit') }}</p>
            </td>
            <td :data-label="t('groupBuy.gifts.cutoffAt')"><time class="whitespace-nowrap" :datetime="row.cutoff_at">{{ exactDate(row.cutoff_at) }}</time></td>
            <td :data-label="t('groupBuy.gifts.sendAt')"><time class="whitespace-nowrap" :datetime="row.send_at">{{ exactDate(row.send_at) }}</time></td>
            <td :data-label="t('groupBuy.gifts.scheduleCounts')">
              <span class="font-mono tabular-nums">{{ row.preview_count }} / {{ row.locked_at ? row.locked_count : '-' }} / {{ row.issued_at ? row.issued_count : '-' }}</span>
            </td>
            <td :data-label="t('groupBuy.gifts.scheduleState')">
              <div>
                <span :class="row.status === 'retrying' ? 'text-amber-600 dark:text-amber-300' : 'font-medium'">
                  {{ t(`groupBuy.gifts.scheduleStatus.${row.status}`) }}
                </span>
                <span v-if="row.batch_id"> (#{{ row.batch_id }})</span>
                <p v-if="row.retry_at || row.cancelled_at || row.issued_at || row.locked_at" class="mt-1 whitespace-nowrap text-gray-500">
                  {{ exactDate(row.retry_at || row.cancelled_at || row.issued_at || row.locked_at) }}
                </p>
              </div>
            </td>
            <td>
              <button v-if="pending(row)" type="button" class="btn btn-secondary btn-sm whitespace-nowrap"
                :data-testid="`gift-cancel-${row.id}`" @click="cancelError = ''; selected = row">{{ t('groupBuy.gifts.cancelSchedule') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="total > 20" class="flex items-center justify-end gap-2 text-xs">
      <button class="btn btn-secondary p-1.5" :disabled="loading || page <= 1" :aria-label="t('groupBuy.gifts.prevPage')" @click="refresh(page - 1)">
        <Icon name="chevronLeft" class="h-4 w-4" />
      </button>
      <span>{{ page }} / {{ Math.ceil(total / 20) }}</span>
      <button class="btn btn-secondary p-1.5" :disabled="loading || page * 20 >= total" :aria-label="t('groupBuy.gifts.nextPage')" @click="refresh(page + 1)">
        <Icon name="chevronRight" class="h-4 w-4" />
      </button>
    </div>
    <BaseDialog :show="!!selected" :title="t('groupBuy.gifts.cancelSchedule')" @close="!cancelling && (selected = null)">
      <p v-if="selected" class="break-words text-sm">{{ t('groupBuy.gifts.cancelPrompt', { name: selected.name, id: selected.id }) }}</p>
      <p v-if="cancelError" role="alert" class="mt-2 text-sm text-red-600">{{ cancelError }}</p>
      <template #footer>
        <button class="btn btn-secondary" :disabled="cancelling" @click="selected = null">{{ t('common.cancel') }}</button>
        <button class="btn btn-primary" data-testid="gift-cancel-confirm" :disabled="cancelling" @click="cancel">{{ t('groupBuy.gifts.cancelSchedule') }}</button>
      </template>
    </BaseDialog>
    <TotpStepUpDialog :controller="stepUp" />
  </section>
</template>

<style scoped>
.gift-schedules { container-type: inline-size; }
@container (max-width: 60rem) {
  .gb-table, .gb-table tbody, .gb-table tr, .gb-table td {
    display: block;
    min-width: 0;
  }
  .gb-table thead { display: none; }
  .gb-table tr { padding-block: 0.5rem; }
  .gb-table td { border: 0; padding: 0.375rem 0; overflow-wrap: anywhere; }
  .gb-table td[data-label] {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem 0.75rem;
    justify-content: space-between;
    text-align: right;
  }
  .gb-table td[data-label]::before { content: attr(data-label); opacity: 0.75; text-align: left; }
  .gb-table td:last-child { text-align: right; }
  .gb-table tr + tr { border-top: 1px solid var(--surface-border); }
}
</style>
