# ADR-004: Odds acceptance policy and representation

**Status:** Accepted

## Context

An external odds service is the source of truth for prices, which change many times per second during a match. Placement must stay under p99 400 ms at up to 12,000 bets/s with 99.95% availability. The main business risk is **past-posting**: accepting a bet after an event (a goal) when the market should already be suspended.

## Options considered

| Concern | Options |
|---|---|
| Odds moved between quote and placement | (1) Reject on any change; (2) accept if current odds are equal or better for the user, otherwise reject; (3) tolerance band |
| Odds feed slow or down | (1) Fail closed on stale odds; (2) fail open with the last known odds; (3) synchronous call to the odds service per placement |
| Representation | (1) Scaled `int64` (x10^4); (2) decimal library; (3) rational numerator and denominator |

## Decision

- **The client sends the odds it saw and their version.** Each placement node keeps the latest odds per selection in memory from the odds push feed, with version, suspension state and receive time.
  - Same version: accept at those odds.
  - Different version, current odds equal or better for the user: accept and record the current odds.
  - Current odds worse, or market suspended: reject and return the current odds.
- **Fail closed on stale odds.** If the latest odds for a market are older than a freshness threshold, the market is treated as suspended and the placement is rejected as "market unavailable". The threshold is configurable per market type (live vs pre-match), and its value is set by Draftea (assumption A-17). There is no synchronous call to the odds service on the placement path.
- **No live bet delay.** Past-posting is prevented by suspension plus the freshness threshold (assumption A-16).
- **Odds are scaled `int64` with 4 decimals** (1.8333 is stored as 18333). Odds below 1.0000 are rejected, so winnings are never negative (assumption A-19). Payout is `stake_cents * odds / 10^4` in integer arithmetic, rounded down to the centavo (assumption A-13). There is headroom: 10^9 centavos times 10^7 is 10^16, well below the `int64` maximum of about 9.2 x 10^18.

## What we give up

- The house pays the better price when odds move in the user's favour.
- During a slow or failed odds feed, affected markets reject bets. Whether those rejections count against the 99.95% SLO is defined in `docs/operations.md`.
- Fractional odds (for example 5/6) are rounded when ingested.

## Why not the others

- **Rejecting on any change** would reject many in-play bets while prices move several times per second, and the retries would add load during bursts.
- **A tolerance band** is a business and risk rule we should not invent.
- **Fail open** invites past-posting exactly when the feed misbehaves.
- **A synchronous call** puts the odds service's latency and availability inside our p99 and our 99.95% (conflict C-02).
- **A decimal library or rationals** add a dependency or complexity without a benefit at this precision. Throughput is not the deciding factor at 12k/s.

## What would make us change our mind

Draftea requires an in-play bet delay, or the odds provider publishes fractional odds, or odds with more than 4 decimals, as its canonical format.
