package keeper

import (
	"errors"
	"testing"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

// unbonding builds the event staking emits when an unbonding completes, with
// the event and attribute names spelled out: if staking renames them, these
// tests must fail.
func unbonding(delegator, amount string) sdk.Event {
	return sdk.NewEvent("complete_unbonding",
		sdk.NewAttribute("amount", amount),
		sdk.NewAttribute("validator", sdk.ValAddress(testAddr(7)).String()),
		sdk.NewAttribute("delegator", delegator),
	)
}

// endBlockCtx returns a context whose event manager already holds events, as
// the module manager's shared EndBlock event manager does when hold runs.
func endBlockCtx(env *testEnv, events ...sdk.Event) sdk.Context {
	ctx := env.ctx.WithEventManager(sdk.NewEventManager())
	ctx.EventManager().EmitEvents(events)

	return ctx
}

func TestEndBlockerSweepsPendingUnbonding(t *testing.T) {
	w := testAddr(1)
	env := pendingEnv(t, w)
	env.bank.setBalance(env.ctx, w, uakt(100))
	ctx := endBlockCtx(env,
		sdk.NewEvent("transfer", sdk.NewAttribute("recipient", w.String()), sdk.NewAttribute("amount", "40uakt")),
		unbonding(w.String(), "40uakt"),
	)

	require.NoError(t, env.k.EndBlocker(ctx))

	require.Equal(t, uakt(60), env.bank.balance(ctx, w))
	require.Equal(t, uakt(40), env.bank.balance(ctx, holdAddress))

	held, err := env.k.GetBalance(ctx, w)
	require.NoError(t, err)
	require.Equal(t, uakt(40), held)
	require.Equal(t, []proto.Message{
		&types.EventFundsHeld{Wallet: w.String(), Amount: uakt(40), Source: types.SourceUnbonding},
	}, typedEvents(t, ctx))
}

func TestEndBlockerSweepsEachEvent(t *testing.T) {
	w, w2 := testAddr(1), testAddr(2)
	env := pendingEnv(t, w, w2)
	env.bank.setBalance(env.ctx, w, uakt(100))
	env.bank.setBalance(env.ctx, w2, uakt(100))
	ctx := endBlockCtx(env,
		unbonding(w.String(), "10uakt"),
		unbonding(w.String(), "15uakt"),
		unbonding(w2.String(), "5uakt"),
	)

	require.NoError(t, env.k.EndBlocker(ctx))

	require.Equal(t, uakt(75), env.bank.balance(ctx, w))
	require.Equal(t, uakt(95), env.bank.balance(ctx, w2))
	require.Equal(t, uakt(30), env.bank.balance(ctx, holdAddress))

	for wallet, want := range map[string]sdk.Coins{w.String(): uakt(25), w2.String(): uakt(5)} {
		held, err := env.k.GetBalance(ctx, sdk.MustAccAddressFromBech32(wallet))
		require.NoError(t, err)
		require.Equal(t, want, held, wallet)
	}
}

func TestEndBlockerSkips(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := pendingEnv(t, w)
	env.bank.setBalance(env.ctx, w, uakt(100))
	env.bank.setBalance(env.ctx, n, uakt(100))
	ctx := endBlockCtx(env,
		unbonding(n.String(), "40uakt"),
		unbonding(w.String(), ""),
		sdk.NewEvent("complete_redelegation",
			sdk.NewAttribute("amount", "40uakt"),
			sdk.NewAttribute("delegator", w.String()),
		),
	)

	require.NoError(t, env.k.EndBlocker(ctx))

	require.Equal(t, uakt(100), env.bank.balance(ctx, w))
	require.Equal(t, uakt(100), env.bank.balance(ctx, n))
	require.True(t, env.bank.balance(ctx, holdAddress).IsZero())
	require.Empty(t, typedEvents(t, ctx))
}

func TestEndBlockerFailureIsContained(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*testEnv)
		amount string
		failed sdk.Coins
	}{
		{name: "error", setup: func(env *testEnv) { env.bank.err = errors.New("bank failed") }, amount: "40uakt", failed: uakt(40)},
		{name: "panic", setup: func(env *testEnv) { env.bank.panicWith = "bank panicked" }, amount: "40uakt", failed: uakt(40)},
		{name: "bad amount", setup: func(*testEnv) {}, amount: "x", failed: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := testAddr(1)
			env := pendingEnv(t, w)
			env.bank.setBalance(env.ctx, w, uakt(100))
			tc.setup(env)
			ctx := endBlockCtx(env, unbonding(w.String(), tc.amount))

			require.NoError(t, env.k.EndBlocker(ctx))

			// The fake bank moves the coins before it fails; the discarded
			// cache must put them back.
			require.Equal(t, uakt(100), env.bank.balance(ctx, w))
			require.True(t, env.bank.balance(ctx, holdAddress).IsZero())
			requireNothingHeld(t, env, w)

			events := typedEvents(t, ctx)
			require.Len(t, events, 1)
			failed, ok := events[0].(*types.EventHoldFailed)
			require.True(t, ok, "%T", events[0])
			require.Equal(t, w.String(), failed.Wallet)
			require.True(t, failed.Amount.Equal(tc.failed), failed.Amount.String())
			require.NotEmpty(t, failed.Reason)
		})
	}
}

// A panic before the sweep, here an exhausted gas meter at the pending-wallet
// lookup, must be contained like one inside it, and later events still run.
func TestEndBlockerContainsLookupPanic(t *testing.T) {
	w, w2 := testAddr(1), testAddr(2)
	env := pendingEnv(t, w, w2)
	env.bank.setBalance(env.ctx, w, uakt(100))
	ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"), unbonding(w2.String(), "5uakt")).
		WithGasMeter(storetypes.NewGasMeter(0))

	require.NotPanics(t, func() {
		require.NoError(t, env.k.EndBlocker(ctx))
	})

	require.Equal(t, uakt(100), env.bank.balance(env.ctx, w))

	events := typedEvents(t, ctx)
	require.Len(t, events, 2)
	for i, wallet := range []sdk.AccAddress{w, w2} {
		failed, ok := events[i].(*types.EventHoldFailed)
		require.True(t, ok, "%T", events[i])
		require.Equal(t, wallet.String(), failed.Wallet)
		require.Contains(t, failed.Reason, "panic")
	}
}

func requirePending(t *testing.T, env *testEnv, wallet sdk.AccAddress, want bool) {
	t.Helper()

	pending, err := env.k.IsPending(env.ctx, wallet)
	require.NoError(t, err)
	require.Equal(t, want, pending)
}

// drainedEnv returns a pending wallet whose staking records are all gone, as
// after staking has paid out its last unbonding, holding balance.
func drainedEnv(t *testing.T, balance sdk.Coins) (*testEnv, sdk.AccAddress) {
	t.Helper()

	w := testAddr(1)
	env := pendingEnv(t, w)
	delete(env.staking.delegations, w.String())
	env.bank.setBalance(env.ctx, w, balance)

	return env, w
}

func TestEndBlockerUntracksDrainedWallet(t *testing.T) {
	env, w := drainedEnv(t, uakt(40))
	ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.True(t, env.bank.balance(ctx, w).IsZero())
	require.Equal(t, uakt(40), env.bank.balance(ctx, holdAddress))
	requirePending(t, env, w, false)

	// The held balance stays recorded for the claim.
	held, err := env.k.GetBalance(ctx, w)
	require.NoError(t, err)
	require.Equal(t, uakt(40), held)
}

func TestEndBlockerKeepsWalletWithStakeLeft(t *testing.T) {
	cases := []struct {
		name string
		left func(*fakeStaking, string)
	}{
		{name: "delegation", left: func(s *fakeStaking, w string) { s.delegations[w] = true }},
		{name: "unbonding", left: func(s *fakeStaking, w string) { s.unbonding[w] = true }},
		{name: "validator", left: func(s *fakeStaking, w string) { s.validators[w] = true }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, w := drainedEnv(t, uakt(40))
			tc.left(env.staking, w.String())
			ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))

			require.NoError(t, env.k.EndBlocker(ctx))

			require.Equal(t, uakt(40), env.bank.balance(ctx, holdAddress))
			requirePending(t, env, w, true)
		})
	}
}

// A wallet still holding coins of any denom after its last unbonding is swept
// stays tracked.
func TestEndBlockerKeepsWalletHoldingCoins(t *testing.T) {
	uact := sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 1))
	cases := []struct {
		name    string
		balance sdk.Coins
		left    sdk.Coins
	}{
		{name: "bond denom", balance: uakt(41), left: uakt(1)},
		{name: "other denom", balance: uakt(40).Add(uact...), left: uact},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, w := drainedEnv(t, tc.balance)
			ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))

			require.NoError(t, env.k.EndBlocker(ctx))

			require.Equal(t, tc.left, env.bank.balance(ctx, w))
			require.Equal(t, uakt(40), env.bank.balance(ctx, holdAddress))
			requirePending(t, env, w, true)
		})
	}
}

// The coin check stops at the wallet's first coin instead of reading every
// denom the wallet holds.
func TestEndBlockerStopsAtFirstCoin(t *testing.T) {
	others := sdk.NewCoins(
		sdk.NewInt64Coin("adenom", 1),
		sdk.NewInt64Coin("bdenom", 1),
		sdk.NewInt64Coin("cdenom", 1),
	)
	env, w := drainedEnv(t, uakt(40).Add(others...))
	ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))
	env.bank.coinsRead = 0

	require.NoError(t, env.k.EndBlocker(ctx))

	requirePending(t, env, w, true)
	require.Equal(t, 1, env.bank.coinsRead)
}

func TestEndBlockerKeepsWalletAfterFailedSweep(t *testing.T) {
	env, w := drainedEnv(t, uakt(40))
	env.bank.err = errors.New("bank failed")
	ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.Equal(t, uakt(40), env.bank.balance(ctx, w))
	requirePending(t, env, w, true)

	events := typedEvents(t, ctx)
	require.Len(t, events, 1)
	failed, ok := events[0].(*types.EventHoldFailed)
	require.True(t, ok, "%T", events[0])
	require.Equal(t, w.String(), failed.Wallet)
}

// A malformed event naming a pending wallet is a failed sweep for it, even
// though it fails before the amount is known.
func TestEndBlockerKeepsWalletAfterMalformedEvent(t *testing.T) {
	env, w := drainedEnv(t, uakt(15))
	malformed := sdk.NewEvent("complete_unbonding", sdk.NewAttribute("delegator", w.String()))
	ctx := endBlockCtx(env, malformed, unbonding(w.String(), "15uakt"))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.True(t, env.bank.balance(ctx, w).IsZero())
	require.Equal(t, uakt(15), env.bank.balance(ctx, holdAddress))
	requirePending(t, env, w, true)
}

// Untracking costs delegators who are not pending nothing: their completions
// never reach staking.
func TestEndBlockerSkipsStakeCheckForOtherDelegators(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := pendingEnv(t, w)
	env.staking.calls = 0
	ctx := endBlockCtx(env, unbonding(n.String(), "40uakt"))

	require.NoError(t, env.k.EndBlocker(ctx))
	require.Zero(t, env.staking.calls)
}

// A failed completion keeps the wallet tracked even when another of its
// completions in the same block succeeds, in either order.
func TestEndBlockerKeepsWalletWithAnyFailedSweep(t *testing.T) {
	cases := []struct {
		name    string
		amounts []string
	}{
		{name: "failure first", amounts: []string{"x", "15uakt"}},
		{name: "failure last", amounts: []string{"15uakt", "x"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, w := drainedEnv(t, uakt(15))
			var events []sdk.Event
			for _, amount := range tc.amounts {
				events = append(events, unbonding(w.String(), amount))
			}

			ctx := endBlockCtx(env, events...)
			require.NoError(t, env.k.EndBlocker(ctx))

			require.True(t, env.bank.balance(ctx, w).IsZero())
			require.Equal(t, uakt(15), env.bank.balance(ctx, holdAddress))
			held, err := env.k.GetBalance(ctx, w)
			require.NoError(t, err)
			require.Equal(t, uakt(15), held)
			requirePending(t, env, w, true)
		})
	}
}

// Staking completes every mature unbonding before hold runs; every completion
// of a wallet in the block is swept before the wallet is untracked.
func TestEndBlockerSweepsEveryEventBeforeUntracking(t *testing.T) {
	env, w := drainedEnv(t, uakt(25))
	ctx := endBlockCtx(env, unbonding(w.String(), "10uakt"), unbonding(w.String(), "15uakt"))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.True(t, env.bank.balance(ctx, w).IsZero())
	require.Equal(t, uakt(25), env.bank.balance(ctx, holdAddress))
	held, err := env.k.GetBalance(ctx, w)
	require.NoError(t, err)
	require.Equal(t, uakt(25), held)
	requirePending(t, env, w, false)
}

func TestEndBlockerKeepsWalletWhenFundsCheckFails(t *testing.T) {
	cases := []struct {
		name  string
		fault func(*testEnv)
	}{
		{name: "staking error", fault: func(env *testEnv) { env.staking.err = errors.New("staking failed") }},
		{name: "staking panic", fault: func(env *testEnv) { env.staking.panicWith = "staking panicked" }},
		{name: "balance read panic", fault: func(env *testEnv) { env.bank.readPanic = "bank panicked" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, w := drainedEnv(t, uakt(40))
			tc.fault(env)
			ctx := endBlockCtx(env, unbonding(w.String(), "40uakt"))

			require.NotPanics(t, func() {
				require.NoError(t, env.k.EndBlocker(ctx))
			})

			require.Equal(t, uakt(40), env.bank.balance(ctx, holdAddress))
			requirePending(t, env, w, true)
		})
	}
}

// A completion that paid nothing (a fully slashed entry) still ends the
// wallet's last unbonding.
func TestEndBlockerUntracksAfterEmptyCompletion(t *testing.T) {
	env, w := drainedEnv(t, sdk.NewCoins())
	ctx := endBlockCtx(env, unbonding(w.String(), ""))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.True(t, env.bank.balance(ctx, w).IsZero())
	require.True(t, env.bank.balance(ctx, holdAddress).IsZero())
	require.Empty(t, typedEvents(t, ctx))
	requirePending(t, env, w, false)
}

func TestEndBlockerMissingAttributes(t *testing.T) {
	w := testAddr(1)
	env := pendingEnv(t, w)
	env.bank.setBalance(env.ctx, w, uakt(100))
	ctx := endBlockCtx(env, sdk.NewEvent("complete_unbonding", sdk.NewAttribute("amount", "40uakt")))

	require.NoError(t, env.k.EndBlocker(ctx))

	require.Equal(t, uakt(100), env.bank.balance(ctx, w))
	events := typedEvents(t, ctx)
	require.Len(t, events, 1)
	failed, ok := events[0].(*types.EventHoldFailed)
	require.True(t, ok, "%T", events[0])
	require.Empty(t, failed.Wallet)
	require.Contains(t, failed.Reason, "complete_unbonding")
}
