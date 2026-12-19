package types

const (
	ModuleName = "lockup"

	StoreKey = ModuleName

	QuerierRoute = ModuleName
)

var (
	// LocksByDateKey prefixes the expiration queue: key prefix + unlock time
	// (8 bytes, big-endian Unix seconds) + account address bytes, value the
	// amount (math.Int) that account has locked until that time.
	LocksByDateKey = []byte("locks_by_date")
	// LocksByAddressKey prefixes each account's locks: key prefix + account
	// address bytes, value a Locks list sorted by unlock date, one entry per
	// date.
	LocksByAddressKey = []byte("locks_by_address")

	// SharesBeforeKey prefixes the staking hooks' note of a delegation's
	// shares before a staking change: key prefix + length of the delegator
	// address (1 byte) + delegator address bytes + length of the validator
	// address (1 byte) + validator address bytes, value the shares
	// (math.LegacyDec). A note is written and deleted within one staking
	// change, so committed state never holds one. The prefix sorts before
	// both lock prefixes, outside every range the module iterates.
	SharesBeforeKey = []byte{0x01}
)
