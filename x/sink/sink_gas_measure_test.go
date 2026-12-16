//go:build e2e.perf

package sink_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sinktypes "pkg.akt.dev/go/node/sink/v1"
)

// TestReporterGasMeasure logs delivered/simulated gas for the reporter's transactions. It only measures.
func TestReporterGasMeasure(t *testing.T) {
	// A generous limit, so every transaction runs to completion and reports the gas it needs.
	const adj = 5.0

	t.Run("lone vote", func(t *testing.T) {
		g := newGasProbe(t, 3)
		p := g.prepare(t, 0, adj, g.h.reportMsg(t, 0, 1, sinktypes.OutcomeMinted))
		logRatio(t, "1 lone vote", p, g.h.deliverBytes(t, p.bz))
	})

	t.Run("votes in one block", func(t *testing.T) {
		for _, members := range []int{3, 5} {
			for _, outcome := range []sinktypes.Outcome{sinktypes.OutcomeMinted, sinktypes.OutcomeVoided} {
				g := newGasProbe(t, members)
				ps, res := g.quorum(t, adj, outcome)
				for i := range ps {
					logRatio(t, fmt.Sprintf("%d members %s vote %d of block", members, outcome, i+1), ps[i], res[i])
				}
			}
		}
	})

	t.Run("votes in consecutive blocks", func(t *testing.T) {
		g := newGasProbe(t, 3)
		ps := make([]prepared, 0, 3)
		for i := 0; i < 3; i++ {
			ps = append(ps, g.prepare(t, i, adj, g.h.reportMsg(t, i, 1, sinktypes.OutcomeMinted)))
		}
		for i := range ps {
			logRatio(t, fmt.Sprintf("2/3 vote %d, one per block", i+1), ps[i], g.h.deliverBytes(t, ps[i].bz))
		}
	})

	t.Run("veto and refund", func(t *testing.T) {
		g := newGasProbe(t, 3)
		g.quorum(t, adj, sinktypes.OutcomeVoided)
		veto := g.prepare(t, 1, adj, &sinktypes.MsgVetoVoid{
			Signer: g.h.reporterAddress(1),
			ID:     g.h.id(1),
			Reason: "No Solana status at finalized slot 1234",
		})
		logRatio(t, "4 veto", veto, g.h.deliverBytes(t, veto.bz))

		g = newGasProbe(t, 3)
		g.quorum(t, adj, sinktypes.OutcomeVoided)
		g.h.commitBlock(t, time.Unix(g.h.transfer(t, 1).Settlement.ChallengeEnd, 0).UTC())
		refund := g.prepare(t, 0, adj, &sinktypes.MsgFinalizeRefund{
			Executor: g.h.reporterAddress(0),
			ID:       g.h.id(1),
		})
		logRatio(t, "4 refund", refund, g.h.deliverBytes(t, refund.bz))
		require.Equal(t, sinktypes.StatusRefunded, g.h.transfer(t, 1).Status)
	})
}
