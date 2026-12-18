package client

// unjudged_weight.go — the ONE rule that turns a salience score into the
// `weight` seed sent on POST /api/v1/records, shared by Create and the Add
// records path.

// unjudgedWeightSeed is the weight seed sent for an explicit score of 0
// ("unjudged"). It mirrors the engine's UnjudgedValuePrior (AnhurDB
// server/cognitive/weight.go, ValueFromScore(score < 1) = 0.5): a record nobody
// judged sits at the neutral prior, not at the bottom of the scale.
const unjudgedWeightSeed = 0.5

// weightSeedForScore maps a score to the client-side weight seed.
//
//   - score >= 1 : score / 10 (unchanged historical behaviour).
//   - score == 0 : unjudgedWeightSeed (0.5), NOT 0/10 = 0.0.
//   - score < 0  : score / 10, exactly as before (the engine clamps to [0,1]).
//
// Junior Tip [why 0 must not become weight 0.0]: the engine stores the client's
// weight as given (it only clamps to [0,1]) and treats score 0 as "unjudged"
// (prior 0.5). Sending weight 0.0 for an unjudged record would park it in the
// narrowest vector band until the next recompute, the opposite of "unjudged".
// Aggregate writers (summaries, hubs, documents) rely on this to avoid being
// invented a salience of 5 (V = 0.444, below the prior).
func weightSeedForScore(score int) float64 {
	if score == 0 {
		return unjudgedWeightSeed
	}
	return float64(score) / 10
}
