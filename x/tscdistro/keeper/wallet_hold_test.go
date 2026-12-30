package keeper_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdkmath "cosmossdk.io/math"

	abci "github.com/cometbft/cometbft/abci/types"

	"github.com/cosmos/cosmos-sdk/codec/unknownproto"
	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// holdFixture is a fixture whose holder holds tsc.rewards.wallet.hold and
// whose releaser holds tsc.rewards.wallet.release, and nothing else.
func holdFixture(t *testing.T) (*fixture, sdk.AccAddress, sdk.AccAddress) {
	t.Helper()
	f := newFixture(t)
	holder, releaser := addr("wallet holder"), addr("wallet releaser")
	f.actions.grant(holder, types.ActionWalletHold)
	f.actions.grant(releaser, types.ActionWalletRelease)
	return f, holder, releaser
}

func (f *fixture) hold(signer sdk.AccAddress, wallets ...sdk.AccAddress) error {
	_, err := f.ms.HoldWallets(f.ctx, &types.MsgHoldWallets{Signer: signer.String(), Wallets: texts(wallets)})
	return err
}

func (f *fixture) releaseHolds(signer sdk.AccAddress, wallets ...sdk.AccAddress) error {
	_, err := f.ms.ReleaseWallets(f.ctx, &types.MsgReleaseWallets{Signer: signer.String(), Wallets: texts(wallets)})
	return err
}

func texts(as []sdk.AccAddress) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.String()
	}
	return out
}

func wallets(n int) []sdk.AccAddress {
	out := make([]sdk.AccAddress, n)
	for i := range out {
		out[i] = addr("wallet " + string(rune('a'+i%26)) + strings.Repeat("x", i/26))
	}
	return out
}

// walletEvents is the wallet and signer of each event of the type given,
// in order. It also requires each event's attributes to be exactly the
// wallet and the signer, so an event that carries anything more (a reason,
// say) fails.
func walletEvents(t *testing.T, ctx sdk.Context, typ string) [][2]string {
	t.Helper()
	var out [][2]string
	for _, e := range ctx.EventManager().Events() {
		if e.Type != typ {
			continue
		}
		msg, err := sdk.ParseTypedEvent(abci.Event(e))
		require.NoError(t, err)
		var pair [2]string
		switch ev := msg.(type) {
		case *types.EventWalletHeld:
			pair = [2]string{ev.Wallet, ev.Signer}
		case *types.EventWalletReleased:
			pair = [2]string{ev.Wallet, ev.Signer}
		default:
			t.Fatalf("unexpected event %T", msg)
		}
		require.Equal(t, []abci.EventAttribute{
			{Key: "signer", Value: `"` + pair[1] + `"`, Index: false},
			{Key: "wallet", Value: `"` + pair[0] + `"`, Index: false},
		}, attrs(e), "the event's exact attributes")
		out = append(out, pair)
	}
	return out
}

// attrs is an event's attributes as ABCI gives them, without the msg_index
// the SDK adds when it runs a transaction.
func attrs(e sdk.Event) []abci.EventAttribute {
	var out []abci.EventAttribute
	for _, a := range e.Attributes {
		if a.Key == "msg_index" {
			continue
		}
		out = append(out, abci.EventAttribute{Key: a.Key, Value: a.Value, Index: a.Index})
	}
	return out
}

// Section 10, the count: 1 to 100 wallets, else ErrNoWallets or
// ErrTooManyWallets, for a hold and a release alike.
func TestWalletHoldCount(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	require.ErrorIs(t, f.hold(holder), types.ErrNoWallets)
	require.ErrorIs(t, f.releaseHolds(releaser), types.ErrNoWallets)
	ws := wallets(101)
	require.ErrorIs(t, f.hold(holder, ws...), types.ErrTooManyWallets)
	require.ErrorIs(t, f.releaseHolds(releaser, ws...), types.ErrTooManyWallets)
	require.Empty(t, f.storeDump())
	require.NoError(t, f.hold(holder, ws[:100]...), "100 wallets")
	require.Len(t, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletHeld"), 100)
	require.NoError(t, f.releaseHolds(releaser, ws[:100]...), "100 wallets")
	require.Len(t, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletReleased"), 100)
	require.Empty(t, f.storeDump())
}

// Section 10, the fields: each wallet and the signer a canonical address
// (and each wallet one a reward can be paid to, 20 or 32 bytes), no wallet
// twice. Any failure fails the whole message and holds nothing.
func TestWalletHoldValidation(t *testing.T) {
	good := addr("good wallet")
	zeros := make([]byte, 32)
	zeros[31] = 1
	long := make([]byte, 33)
	long[0] = 1
	for _, tc := range []struct {
		name   string
		signer string
		ws     []string
		want   error
	}{
		{"an empty wallet", "", []string{good.String(), ""}, types.ErrInvalidAddress},
		{"not an address", "", []string{good.String(), "tsc1nope"}, types.ErrInvalidAddress},
		{"upper case", "", []string{good.String(), strings.ToUpper(addr("x").String())}, types.ErrInvalidAddress},
		{"another prefix", "", []string{good.String(), sdk.MustBech32ifyAddressBytes("other", addr("x"))}, types.ErrInvalidAddress},
		{"32 bytes starting with twelve zeros", "", []string{good.String(), sdk.AccAddress(zeros).String()}, types.ErrInvalidAddress},
		{"33 bytes", "", []string{good.String(), sdk.AccAddress(long).String()}, types.ErrInvalidAddress},
		{"a bad signer", "nope", []string{good.String()}, types.ErrInvalidAddress},
		{"a wallet twice", "", []string{good.String(), addr("x").String(), good.String()}, types.ErrDuplicateWallet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, holder, releaser := holdFixture(t)
			for _, s := range []struct {
				signer sdk.AccAddress
				send   func(signer string) error
			}{
				{holder, func(signer string) error {
					_, err := f.ms.HoldWallets(f.ctx, &types.MsgHoldWallets{Signer: signer, Wallets: tc.ws})
					return err
				}},
				{releaser, func(signer string) error {
					_, err := f.ms.ReleaseWallets(f.ctx, &types.MsgReleaseWallets{Signer: signer, Wallets: tc.ws})
					return err
				}},
			} {
				signer := s.signer.String()
				switch tc.signer {
				case "nope":
					signer = "nope"
				}
				require.ErrorIs(t, s.send(signer), tc.want)
				require.Empty(t, f.storeDump(), "nothing is held")
				require.Empty(t, f.ctx.EventManager().Events())
			}
		})
	}
	// A message with only the signer and good wallets, a 32-byte one among
	// them, is enough.
	f, holder, _ := holdFixture(t)
	b32 := make([]byte, 32)
	b32[0] = 1
	require.NoError(t, f.hold(holder, good, sdk.AccAddress(b32)))
}

// Section 10, the fields: a hold and a release have only signer (1) and
// wallets (2). An old message that still sends a reason as field 3 is
// refused by the SDK's unknown-field check, as a transaction is decoded,
// rather than having the reason dropped without a word.
func TestWalletHoldMessagesHaveNoReason(t *testing.T) {
	w := addr("held")
	for _, msg := range []interface {
		Marshal() ([]byte, error)
		Reset()
		ProtoMessage()
		String() string
	}{
		&types.MsgHoldWallets{Signer: addr("signer").String(), Wallets: []string{w.String()}},
		&types.MsgReleaseWallets{Signer: addr("signer").String(), Wallets: []string{w.String()}},
	} {
		bz, err := msg.Marshal()
		require.NoError(t, err)
		require.NoError(t, unknownproto.RejectUnknownFieldsStrict(bz, msg, nil))
		// Field 3, wire type 2 (a string): the old reason.
		old := append(append([]byte{}, bz...), 0x1a, 0x06, 'r', 'e', 'v', 'i', 'e', 'w')
		require.ErrorContains(t, unknownproto.RejectUnknownFieldsStrict(old, msg, nil), "3", "%T", msg)
	}
}

// Section 10, the actions: a hold needs tsc.rewards.wallet.hold and a
// release tsc.rewards.wallet.release, neither with a scope; neither allows the
// other, and tsc.rewards.nano.release allows neither.
func TestWalletHoldActionsAreSeparate(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	w := addr("held")
	require.ErrorIs(t, f.hold(releaser, w), distrotypes.ErrUnauthorized)
	require.ErrorIs(t, f.hold(f.signer, w), distrotypes.ErrUnauthorized, "the Nano release action")
	require.ErrorIs(t, f.hold(addr("nobody"), w), distrotypes.ErrUnauthorized)
	require.Empty(t, f.storeDump())
	require.NoError(t, f.hold(holder, w))
	before := f.storeDump()
	require.ErrorIs(t, f.releaseHolds(holder, w), distrotypes.ErrUnauthorized)
	require.ErrorIs(t, f.releaseHolds(f.signer, w), distrotypes.ErrUnauthorized)
	require.Equal(t, before, f.storeDump())
	require.NoError(t, f.releaseHolds(releaser, w))
	// A Nano release needs its own action: the wallet actions do not
	// allow it.
	f.licenses.add(w, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	_, err := f.release(holder, item(w, "2026-09-07"))
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized)
	_, err = f.release(releaser, item(w, "2026-09-07"))
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized)
}

// Section 10, the effects: a hold stores the wallet, the signer, the block
// and its time and nothing else, one EventWalletHeld per wallet in the
// message's order with only the wallet and the signer; a wallet already on
// hold fails the whole message (no wallet changes); a release deletes the
// holds, one EventWalletReleased per wallet with only the wallet and the
// signer; a wallet not on hold fails the whole release.
func TestWalletHoldEffects(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	a, b, c := addr("a"), addr("b"), addr("c")
	require.NoError(t, f.hold(holder, b, a))
	require.Equal(t, [][2]string{{b.String(), holder.String()}, {a.String(), holder.String()}},
		walletEvents(t, f.ctx, "tscdistro.v1.EventWalletHeld"))
	got, err := f.k.WalletHolds.Get(f.ctx, a)
	require.NoError(t, err)
	require.Equal(t, types.WalletHold{Wallet: a.String(), HeldBy: holder.String(), HeldHeight: 7, HeldTime: fixtureTime}, got)
	// The stored bytes are exactly the record's four fields (numbers 1, 3,
	// 4 and 5): no reason is kept.
	want, err := (&types.WalletHold{Wallet: a.String(), HeldBy: holder.String(), HeldHeight: 7, HeldTime: fixtureTime}).Marshal()
	require.NoError(t, err)
	require.Equal(t, string(want), f.storeDump()[string(append([]byte{101}, a...))])
	for _, w := range []sdk.AccAddress{a, b} {
		held, err := f.k.IsWalletHeld(f.ctx, w)
		require.NoError(t, err)
		require.True(t, held)
	}

	// All or nothing: c is new, a is on hold already.
	before := f.storeDump()
	f.ctx = f.ctx.WithEventManager(sdk.NewEventManager())
	require.ErrorIs(t, f.hold(holder, c, a), types.ErrWalletAlreadyOnHold)
	require.Equal(t, before, f.storeDump())
	held, err := f.k.IsWalletHeld(f.ctx, c)
	require.NoError(t, err)
	require.False(t, held, "c is not held: the whole message failed")
	require.ErrorIs(t, f.releaseHolds(releaser, a, c), types.ErrWalletHoldNotFound)
	require.Equal(t, before, f.storeDump())

	require.NoError(t, f.releaseHolds(releaser, a))
	require.Equal(t, [][2]string{{a.String(), releaser.String()}}, walletEvents(t, f.ctx, "tscdistro.v1.EventWalletReleased"))
	held, err = f.k.IsWalletHeld(f.ctx, a)
	require.NoError(t, err)
	require.False(t, held)
	require.ErrorIs(t, f.releaseHolds(releaser, a), types.ErrWalletHoldNotFound, "released already")
	// Held again after a release: a new hold, with the new block.
	f.ctx = f.ctx.WithBlockHeight(9).WithBlockTime(fixtureTime.Add(time.Hour))
	require.NoError(t, f.hold(holder, a))
	got, err = f.k.WalletHolds.Get(f.ctx, a)
	require.NoError(t, err)
	require.Equal(t, types.WalletHold{Wallet: a.String(), HeldBy: holder.String(), HeldHeight: 9, HeldTime: fixtureTime.Add(time.Hour)}, got)
}

// Section 10, the claim check: a held wallet's every reward is refused with
// tsc.claim.wallet_hold, whatever its distribution type, date or reward
// type; a held Nano reward of a held wallet gets every reason that applies,
// the Nano reasons first; other wallets are not affected; after a release
// the reason is gone.
func TestCheckClaimWalletHold(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	w, other := addr("held wallet"), addr("free wallet")
	require.NoError(t, f.hold(holder, w))
	reward := func(typ, rewardType string, recipient sdk.AccAddress, date string, attrs map[string]string) distrotypes.ClaimReward {
		return distrotypes.ClaimReward{DistributionType: typ, Day: day(t, date), Algorithm: 2,
			RewardType: rewardType, Recipient: recipient, Amount: sdkmath.NewInt(5), Attributes: attrs}
	}
	hold := map[string]string{types.HoldStartDateField: "2026-09-08"}
	for _, tc := range []struct {
		name string
		r    distrotypes.ClaimReward
		want []string
	}{
		{"network trust", reward("network", "network.node.trust", w, "2026-12-01", nil), []string{types.ReasonWalletHold}},
		{"staking", reward("staking", "staking.validator", w, "2026-11-30", nil), []string{types.ReasonWalletHold}},
		{"another date", reward("network", "network.node.trust", w, "2027-03-04", nil), []string{types.ReasonWalletHold}},
		{"a released nano reward", reward("network", types.NanoRewardType, w, "2026-12-01", nil), []string{types.ReasonWalletHold}},
		{"a held nano reward", reward("network", types.NanoRewardType, w, "2026-12-01", hold),
			[]string{types.ReasonTooEarly, types.ReasonNotReleased, types.ReasonWalletHold}},
		{"another wallet", reward("network", "network.node.trust", other, "2026-12-01", nil), nil},
		{"another wallet's held nano reward", reward("network", types.NanoRewardType, other, "2026-12-01", hold),
			[]string{types.ReasonTooEarly, types.ReasonNotReleased}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.storeDump()
			got, err := f.k.CheckClaim(f.ctx, tc.r)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Subset(t, f.k.Reasons(), got)
			require.Equal(t, before, f.storeDump(), "the check writes nothing")
		})
	}
	require.NoError(t, f.releaseHolds(releaser, w))
	got, err := f.k.CheckClaim(f.ctx, reward("network", "network.node.trust", w, "2026-12-01", nil))
	require.NoError(t, err)
	require.Empty(t, got, "released: paid again")
}

// Section 10, the queries: one wallet's hold (NotFound when it has none,
// InvalidArgument for a bad address) and every hold a page at a time, in
// address order; the answer does not depend on the block time.
func TestQueryWalletHolds(t *testing.T) {
	f, holder, _ := holdFixture(t)
	q := keeper.NewQuerier(f.k)
	ws := wallets(5)
	require.NoError(t, f.hold(holder, ws...))

	one, err := q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: ws[2].String()})
	require.NoError(t, err)
	require.Equal(t, ws[2].String(), one.Hold.Wallet)
	require.Equal(t, holder.String(), one.Hold.HeldBy)
	_, err = q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: addr("nobody").String()})
	require.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	for _, bad := range []string{"", "nope", strings.ToUpper(ws[0].String())} {
		_, err = q.WalletHold(f.ctx, &types.QueryWalletHoldRequest{Wallet: bad})
		require.Equal(t, codes.InvalidArgument, status.Code(err), "%q: %v", bad, err)
	}
	_, err = q.WalletHold(f.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = q.WalletHolds(f.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	all, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{})
	require.NoError(t, err)
	require.Len(t, all.Holds, 5)
	for i := 1; i < len(all.Holds); i++ {
		a := sdk.MustAccAddressFromBech32(all.Holds[i-1].Wallet)
		b := sdk.MustAccAddressFromBech32(all.Holds[i].Wallet)
		require.Less(t, string(a), string(b), "in address order")
	}
	var paged []types.WalletHold
	var next []byte
	for {
		res, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{Pagination: pageReq(next, 2)})
		require.NoError(t, err)
		require.LessOrEqual(t, len(res.Holds), 2)
		paged = append(paged, res.Holds...)
		if res.Pagination == nil || len(res.Pagination.NextKey) == 0 {
			break
		}
		next = res.Pagination.NextKey
	}
	require.Equal(t, all.Holds, paged)

	f.ctx = f.ctx.WithBlockTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)).WithBlockHeight(2)
	again, err := q.WalletHolds(f.ctx, &types.QueryWalletHoldsRequest{})
	require.NoError(t, err)
	require.Equal(t, all.Holds, again.Holds)
}

// Section 10, genesis: export and import carry every hold with the
// releases, each with only its wallet, held_by, height and time;
// validation refuses a bad wallet or held_by, a missing height or time, and a wallet held twice; import refuses a hold already
// stored.
func TestWalletHoldGenesis(t *testing.T) {
	f, holder, _ := holdFixture(t)
	a, b := addr("g1"), addr("g2")
	require.NoError(t, f.hold(holder, a))
	f.ctx = f.ctx.WithBlockHeight(8).WithBlockTime(fixtureTime.Add(time.Minute))
	require.NoError(t, f.hold(holder, b))
	f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	_, err := f.release(f.signer, item(a, "2026-09-07"))
	require.NoError(t, err)
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []types.WalletHold{
		{Wallet: a.String(), HeldBy: holder.String(), HeldHeight: 7, HeldTime: fixtureTime},
		{Wallet: b.String(), HeldBy: holder.String(), HeldHeight: 8, HeldTime: fixtureTime.Add(time.Minute)},
	}, gs.WalletHolds, "each hold exactly, with no reason")
	require.Len(t, gs.Releases, 1)
	require.NoError(t, gs.Validate())

	g := newFixture(t)
	require.NoError(t, g.k.InitGenesis(g.ctx, gs))
	require.Equal(t, f.storeDump(), g.storeDump())
	again, err := g.k.ExportGenesis(g.ctx)
	require.NoError(t, err)
	require.Equal(t, gs, again)
	h := newFixture(t)
	require.NoError(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: gs.WalletHolds}))
	require.ErrorIs(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: gs.WalletHolds[:1]}), types.ErrInvalidGenesis, "already stored")

	zeros := make([]byte, 32)
	zeros[31] = 1
	hold := gs.WalletHolds[0]
	for _, tc := range []struct {
		name   string
		change func(*types.WalletHold)
		want   error
	}{
		{"wallet", func(h *types.WalletHold) { h.Wallet = "nope" }, types.ErrInvalidAddress},
		{"wallet in upper case", func(h *types.WalletHold) { h.Wallet = strings.ToUpper(h.Wallet) }, types.ErrInvalidAddress},
		{"wallet no reward can be paid to", func(h *types.WalletHold) { h.Wallet = sdk.AccAddress(zeros).String() }, types.ErrInvalidAddress},
		{"held_by", func(h *types.WalletHold) { h.HeldBy = "" }, types.ErrInvalidAddress},
		{"height", func(h *types.WalletHold) { h.HeldHeight = 0 }, types.ErrInvalidGenesis},
		{"time", func(h *types.WalletHold) { h.HeldTime = time.Time{} }, types.ErrInvalidGenesis},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := hold
			tc.change(&bad)
			err := (&types.GenesisState{WalletHolds: []types.WalletHold{bad}}).Validate()
			require.ErrorIs(t, err, types.ErrInvalidGenesis)
			require.ErrorIs(t, err, tc.want)
			h := newFixture(t)
			require.Error(t, h.k.InitGenesis(h.ctx, &types.GenesisState{WalletHolds: []types.WalletHold{bad}}))
			require.Empty(t, h.storeDump())
		})
	}
	dup := &types.GenesisState{WalletHolds: []types.WalletHold{hold, hold}}
	require.ErrorContains(t, dup.Validate(), "held twice")
	require.NotNil(t, types.DefaultGenesis().WalletHolds)
	require.Empty(t, types.DefaultGenesis().WalletHolds)
}
