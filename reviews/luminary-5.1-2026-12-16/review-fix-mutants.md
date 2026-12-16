# Serve review mutant checks

- 2026-12-16 [codex] Applied each mutant separately, ran its focused test with `-count=1`, restored the source, and ran the same test again. Every mutant exited 1 and every restored run exited 0. No mutant remains applied.

| Mutant | Temporary change | Test | Observed failure |
|---|---|---|---|
| N6 | Accumulate `mot` with a plain sum | `TestMotorMeanUsesCompensatedSum` | Motor mean `[0]`, expected `[1]` |
| N9 | Remove the cache read before `Do` | `TestMakingChecksCacheBeforeEveryQueueCall` | Two queue calls, expected one |
| N13 | Remove the making deadline's 503 mapping | `TestMakingDeadlineReturnsServiceUnavailable` | HTTP 500, expected 503 |
| N22 | Format listen and shutdown errors with `%v` instead of `%w` | `TestHTTPLifecycleErrorsWrapCauses` | Both Serve and Shutdown lost their `errors.Is` causes |
| N27 | Ignore an absent output digest in `hasCSV` | `TestHasCSVRequiresOutputDigest` | `has_csv` true with no digest |
| N29 | Remove the waiter's context case | `TestFlightWaiterHonorsOwnCancellation` | Waiter still blocked after one second |

The lifecycle tests run the real HTTP server over `net.Pipe`, including an active request that exceeds the shutdown grace period. Clip tests use the real job queue and store with a gated executable fixture. The waiter test leaves the original job running after the waiter returns its context error, then releases the job and checks its successful completion.
