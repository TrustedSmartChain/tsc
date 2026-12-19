# x/lockup

A lock commits an amount of an account's delegated stake until an unlock date
(`YYYY-MM-DD`, UTC). A lock is active until the start of its unlock date; from
that day on it no longer binds anything. An account can hold one lock per
date.

## Messages

- `MsgLock`: lock an amount until a date (in the future, at most two years
  ahead). The account's delegations must cover all its active locks,
  including the new one.
- `MsgExtend`: move all or part of an active lock to a later date, merging
  into a lock already on that date.
- `MsgSendDelegateAndLock` and `MsgMultiSendDelegateAndLock`: send tokens to
  an account, delegate them for it and lock them, in one message.

EVM callers can lock, extend and send-delegate-and-lock through the lockup
precompile.

## What the chain enforces

- Delegations cover locks. An account's total delegated tokens (its
  delegations to validators of every status, each rounded up to a whole aTSC)
  must stay at or above its total active locks. `MsgLock` and `MsgExtend`
  check this, and the staking hooks refuse any reduction of a delegation (an
  undelegation, the source side of a redelegation) that would break it, by
  any path: a Cosmos message, authz, the EVM staking precompile, a
  governance proposal's message. An increase (a delegation, the destination
  side of a redelegation, a cancelled unbonding) is never refused.
- The check also runs in queries: `eth_estimateGas`, `eth_call` and the EVM
  traces fail a call the chain would refuse.
- Locked tokens cannot leave the account's balance. If an account's active
  locks exceed its delegations, the difference must stay in its bank balance:
  a bank send restriction refuses any transfer of the bond denom that would
  take the balance below it, by any path.

## What an integrator must know

- **An expired lock cannot be extended.** `MsgExtend` refuses a `from_date`
  lock that is no longer active on the block's day. It also refuses the whole
  message if, afterwards, the account's delegations do not cover its active
  locks (for example after a slash, below).
- **Slashing can leave locks above delegations.** The lock check never runs
  in a block-level step (slashing in `BeginBlock`, `EndBlock`, genesis, an
  upgrade), since a refusal there would halt the chain. A slash can therefore
  take an account's delegations below its locks. The locks are not trimmed:
  the difference stays frozen in the account's bank balance until the locks
  expire or the account delegates more. Such an account can still delegate,
  cancel an unbonding and redelegate (moving stake off the slashed
  validator), but cannot undelegate.
- **Locked stake is redelegated only by a top-level `MsgBeginRedelegate`.**
  The ante handler gives each top-level `MsgBeginRedelegate` in a transaction
  one exemption from the lock check for the source side of that redelegation
  (its destination side is an increase). A second reduction of the same
  delegation in the same transaction, such as an undelegation, is checked:
  put the redelegation first. A redelegation sent through authz `MsgExec` or
  the EVM staking precompile gets no exemption, because the ante handler sees
  only a transaction's top-level messages, so it is refused when it would
  move locked stake. The workaround is a top-level `MsgBeginRedelegate`.
  A redelegation can change the account's counted total by up to 2 aTSC
  through rounding (tokens are returned rounded down and each delegation is
  counted rounded up).
- **Expired locks are pruned.** At the end of every block the module deletes
  up to 100 expiration queue entries whose unlock date has begun (UTC), and
  removes those locks from their accounts' lists. A backlog clears at 100
  entries per block. Pruning never changes an account's active locks or any
  query's answer about active locks; a query at an earlier height still shows
  the expired locks that were stored then.

## State

- Locks by address: each account's locks, sorted by unlock date.
- Expiration queue (locks by date): per unlock time and account, the amount
  locked until then. The `total_locked_amount` and `active_locks` queries
  read it.

Genesis export and import carry both, record for record.

While a staking change runs, the staking hooks keep a note of the
delegation's shares from before the change (to tell an increase from a
reduction) under a third prefix, and delete it before the change ends.
Committed state never holds one, and genesis neither exports nor imports
them.
