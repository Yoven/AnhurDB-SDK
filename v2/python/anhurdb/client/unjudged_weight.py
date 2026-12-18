"""The ONE rule that turns a salience score into the ``weight`` seed.

One domain: the client-side ``weight`` sent on ``POST /api/v1/records``. Both
write paths (``create()`` and ``add()``'s records door) call
:func:`weight_seed_for_score`, so the rule cannot fork between them.
"""

#: Weight seed sent for an explicit score of 0 ("unjudged"). Mirrors the
#: engine's ``UnjudgedValuePrior`` (AnhurDB ``server/cognitive/weight.go``,
#: ``ValueFromScore(score < 1) = 0.5``): a record nobody judged sits at the
#: neutral prior, not at the bottom of the scale.
UNJUDGED_WEIGHT_SEED: float = 0.5


def weight_seed_for_score(score: int) -> float:
    """Map a score to the client-side weight seed.

    * ``score >= 1``: ``score / 10`` (unchanged historical behaviour).
    * ``score == 0``: :data:`UNJUDGED_WEIGHT_SEED` (0.5), NOT ``0 / 10 = 0.0``.
    * ``score < 0``: ``score / 10``, exactly as before (the engine clamps to [0, 1]).

    Junior Tip [why 0 must not become weight 0.0]: the engine stores the
    client's weight as given (it only clamps to [0, 1]) and reads score 0 as
    "unjudged" (prior 0.5). Sending weight 0.0 for an unjudged record would
    park it in the narrowest vector band until the next recompute. Aggregate
    writers (summaries, hubs, documents) pass score 0 so they are not invented
    a salience of 5 (V = 0.444, below the prior).
    """
    if score == 0:
        return UNJUDGED_WEIGHT_SEED
    return score / 10
