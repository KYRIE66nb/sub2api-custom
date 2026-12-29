import type { User } from '@/types'

type Wallet = Pick<User, 'balance' | 'cash_balance' | 'bonus_balance'>

// The existing balance is inclusive. Older cached profiles lack one or both
// breakdown fields; subtract once, preserving debt and the ledger's precision.
export function walletAmounts(user?: Wallet | null) {
  const bonus = Number(user?.bonus_balance ?? 0)
  const cash = user?.cash_balance != null
    ? Number(user.cash_balance)
    : Number((Number(user?.balance ?? 0) - bonus).toFixed(8))
  return { cash, bonus }
}
