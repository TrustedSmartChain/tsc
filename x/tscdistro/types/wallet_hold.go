package types

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// Wallet holds (the TSC Distro Module's Technical reference, section 10;
// D-26). The SDK has none of its own (its D-204); this module's were
// modelled on the ones it removed.

// ParseWallet checks that wallet is an address a reward can be paid to and
// returns its bytes, the WalletHolds key: a canonical bech32 account
// address (the form String gives) of 20 or 32 bytes, and not a 32-byte
// address that starts with twelve zero bytes, the rule the distro module
// holds a claim's recipient to (merkle.AddressWord). A hold of any other
// address could never stop a claim. ErrInvalidAddress otherwise, naming
// field.
func ParseWallet(field, wallet string) (sdk.AccAddress, error) {
	addr, err := distrotypes.ParseAddress(field, wallet)
	if err != nil {
		return nil, ErrInvalidAddress.Wrapf("%s %q: %s", field, wallet, err)
	}
	if _, err := merkle.AddressWord(addr); err != nil {
		return nil, ErrInvalidAddress.Wrapf("%s %s: %s", field, wallet, err)
	}
	return addr, nil
}

// ValidateWalletReason checks a hold's or a release's reason: required, at
// most MaxWalletReasonBytes bytes, UTF-8 text with a visible character and
// none of the control characters the distro module refuses in free text
// (distrotypes.ValidateText). ErrInvalidReason otherwise.
func ValidateWalletReason(reason string) error {
	if err := distrotypes.ValidateText("reason", reason, MaxWalletReasonBytes, true, ErrInvalidReason); err != nil {
		return ErrInvalidReason.Wrap(err.Error())
	}
	return nil
}

// CheckWalletCount fails with ErrNoWallets when n is 0 and with
// ErrTooManyWallets when it is above MaxWalletsPerMsg.
func CheckWalletCount(n int) error {
	if n == 0 {
		return ErrNoWallets.Wrap("name at least one wallet")
	}
	if n > MaxWalletsPerMsg {
		return ErrTooManyWallets.Wrapf("%d wallets, more than %d", n, MaxWalletsPerMsg)
	}
	return nil
}

// Validate checks one stored hold on its own: the wallet one a reward can
// be paid to (ParseWallet), held_by a canonical address, the reason as a
// message's (ValidateWalletReason), and a held_height of at least 1 with a
// held_time. It returns the wallet's bytes.
func (h WalletHold) Validate() (sdk.AccAddress, error) {
	addr, err := ParseWallet("wallet", h.Wallet)
	if err != nil {
		return nil, err
	}
	if _, err := distrotypes.ParseAddress("held_by", h.HeldBy); err != nil {
		return nil, ErrInvalidAddress.Wrapf("held_by %q: %s", h.HeldBy, err)
	}
	if err := ValidateWalletReason(h.Reason); err != nil {
		return nil, err
	}
	if h.HeldHeight < 1 || h.HeldTime.IsZero() {
		return nil, ErrInvalidGenesis.Wrapf("the hold of %s has no height or time", h.Wallet)
	}
	return addr, nil
}
