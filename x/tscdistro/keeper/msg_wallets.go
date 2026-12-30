package keeper

import (
	"context"
	"fmt"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// Wallet holds (Technical reference, section 10; D-26). A held wallet's
// rewards are refused by the claim check (tsc.claim.wallet_hold) for every
// date, distribution type and reward type until it is released. No
// distribution changes: a date with an unpaid reward of a held wallet stays
// finalized and does not close. Voting, licenses, stake and coins already
// in the wallet are not affected. The actions take no scope and are separate.
// Neither message is fee-exempt: both pay the normal fee.

// HoldWallets puts each wallet on hold, recording the signer, the block and
// its time. It checks, before any write (walletsMsg): 1 to
// MaxWalletsPerMsg wallets (ErrNoWallets, ErrTooManyWallets), the signer
// and each wallet a valid address (ErrInvalidAddress), no wallet listed
// twice (ErrDuplicateWallet), that the signer holds
// tsc.rewards.wallet.hold (the distro module's ErrUnauthorized), and then that no wallet is on hold already
// (ErrWalletAlreadyOnHold). If any check fails no wallet changes. Then it
// writes every hold and emits one EventWalletHeld per wallet, in the
// message's order.
func (m msgServer) HoldWallets(ctx context.Context, msg *types.MsgHoldWallets) (res *types.MsgHoldWalletsResponse, err error) {
	defer recordMsg(ctx, MsgNameHoldWallets, telemetry.Now(), &res, &err)
	signer, wallets, err := m.walletsMsg(ctx, msg.Signer, types.ActionWalletHold, msg.Wallets)
	if err != nil {
		return nil, err
	}
	for i, w := range wallets {
		held, err := m.IsWalletHeld(ctx, w.addr)
		if err != nil {
			return nil, err
		}
		if held {
			return nil, types.ErrWalletAlreadyOnHold.Wrapf("wallets[%d], %s, is on hold already", i, w.text)
		}
	}
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	for _, w := range wallets {
		if err := m.WalletHolds.Set(ctx, w.addr, types.WalletHold{
			Wallet:     w.text,
			HeldBy:     signer,
			HeldHeight: sdkCtx.BlockHeight(),
			HeldTime:   sdkCtx.BlockTime().UTC(),
		}); err != nil {
			return nil, err
		}
	}
	for _, w := range wallets {
		if err := sdkCtx.EventManager().EmitTypedEvent(&types.EventWalletHeld{Wallet: w.text, Signer: signer}); err != nil {
			return nil, err
		}
	}
	incr(ctx, MetricWalletsHeld, len(wallets))
	return &types.MsgHoldWalletsResponse{}, nil
}

// ReleaseWallets releases each wallet's hold, deleting it, so the wallet's
// rewards are paid again. It makes HoldWallets' checks, with
// tsc.rewards.wallet.release, and then that every wallet is on hold
// (ErrWalletHoldNotFound). If any check fails no wallet changes. Then it
// deletes every hold and emits one EventWalletReleased per wallet, in the
// message's order.
func (m msgServer) ReleaseWallets(ctx context.Context, msg *types.MsgReleaseWallets) (res *types.MsgReleaseWalletsResponse, err error) {
	defer recordMsg(ctx, MsgNameReleaseWallets, telemetry.Now(), &res, &err)
	signer, wallets, err := m.walletsMsg(ctx, msg.Signer, types.ActionWalletRelease, msg.Wallets)
	if err != nil {
		return nil, err
	}
	for i, w := range wallets {
		held, err := m.IsWalletHeld(ctx, w.addr)
		if err != nil {
			return nil, err
		}
		if !held {
			return nil, types.ErrWalletHoldNotFound.Wrapf("wallets[%d], %s, is not on hold", i, w.text)
		}
	}
	for _, w := range wallets {
		if err := m.WalletHolds.Remove(ctx, w.addr); err != nil {
			return nil, err
		}
	}
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	for _, w := range wallets {
		if err := sdkCtx.EventManager().EmitTypedEvent(&types.EventWalletReleased{Wallet: w.text, Signer: signer}); err != nil {
			return nil, err
		}
	}
	incr(ctx, MetricWalletsReleased, len(wallets))
	return &types.MsgReleaseWalletsResponse{}, nil
}

// heldWallet is one wallet of a hold or release message: its bytes, the
// WalletHolds key, and its canonical text.
type heldWallet struct {
	addr sdk.AccAddress
	text string
}

// walletsMsg makes the checks a hold and a release share, which read
// nothing but the signer's grant, in this order: the wallet count, the
// signer's address, each wallet (types.ParseWallet), no wallet twice, and
// the action. It returns the signer's canonical text and the
// wallets, in the message's order.
func (k Keeper) walletsMsg(ctx context.Context, signer, action string, wallets []string) (string, []heldWallet, error) {
	if err := types.CheckWalletCount(len(wallets)); err != nil {
		return "", nil, err
	}
	_, signerText, err := k.canonical("signer", signer)
	if err != nil {
		return "", nil, err
	}
	out := make([]heldWallet, len(wallets))
	seen := make(map[string]int, len(wallets))
	for i, w := range wallets {
		addr, err := types.ParseWallet(fmt.Sprintf("wallets[%d]", i), w)
		if err != nil {
			return "", nil, err
		}
		if j, dup := seen[string(addr)]; dup {
			return "", nil, types.ErrDuplicateWallet.Wrapf("wallets[%d] and wallets[%d] are both %s", j, i, w)
		}
		seen[string(addr)] = i
		out[i] = heldWallet{addr: addr, text: w}
	}
	if err := k.requireAction(ctx, signerText, action); err != nil {
		return "", nil, err
	}
	return signerText, out, nil
}
