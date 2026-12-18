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
)
