# After

- 2026-12-16 [sol] Hickey review found the read set already present in the detector's arm reports, including unplaced logs. The carry rule now uses that value instead of absence from a pack. Two regressions cover a pack move and a held placement. Missing evidence still carries, with an incomplete total.
- 2026-12-16 [sol] Armstrong review checked that proposal output is still read only and no server write path was introduced. The Python batch failure work remains blocked by the sandbox. No claim is made about submitter behaviour that has not been built or tested.
- 2026-12-16 [sol] Helland and Kleppmann review found that snapshot W describes a read, not an entry's write time. Both proposal files now record their own read W and previous hashes for every line. The Anam request describes an atomic identity guard, a session guard for newly added facts, retry behaviour, partial batches and the current changes API's limits.

- 2026-12-16 [sol] The later local copy under .submitter-wip resolved the earlier Python sandbox blocker. Hickey and Armstrong review separates snapshot membership from proposal membership and uses the detector's placed clips to decide recording carries. Read logs no longer discard links to clips this run could not place. The missing cache test accepts the existing partial-proposal result and checks its emitted flight and carried report. ReasonLogNotNamed now names the held event reason, with an explain regression.
- 2026-12-16 [sol] Lamport and Gray review checks source and content hash at both snapshots, with the changes log covering intervening writes. An unchanged omitted fact is accepted even when another source owns it. Evidence links and absolute session paths take part in membership. Later batch failures name acknowledged batches and mark an unknown POST outcome as possibly written. The client still cannot close the preflight to POST race. Carried arms leave at and ended_at measured from read arms. Regenerating the watermark header after any Anam write changes file bytes and voids an approval digest.

## Verification

The current local submitter suite ran successfully. New or updated regressions cover unchanged omitted session facts, other sources, source changes, event log_id and recording_id links, absolute paths without session_id, optional membership fields, later preflight exceptions, timeouts, network errors and a non-JSON HTTP response on batch 2. The fake HTTP response does not contact a server. Before the submitter fix, regressions reproduced the unaccounted identity refusal, missed memberships and uncaught exceptions.

Go regressions cover recording carries when a clip placement is missing or its cache cannot be read, removal of an old link when the clip was placed elsewhere, pack moves and the named no-log held reason. A missing clip cache yields the existing partial-proposal error while preserving the emitted flight. The test checks that flight and the carried report.

Actual current results follow. Python ran inside .submitter-wip/scripts. Go used a local temporary build cache. The network module proxy and checksum lookups were disabled.

```text
python3 -I -m unittest
................................................
----------------------------------------------------------------------
Ran 48 tests in 0.143s

OK

GOCACHE=/private/tmp/rung-43-review-gocache GOPROXY=off GOSUMDB=off go test ./internal/propose -count=1
ok  	github.com/mattjoyce/fpv-workbench/internal/propose	16.435s

GOCACHE=/private/tmp/rung-43-review-gocache GOPROXY=off GOSUMDB=off go vet ./internal/propose
exit 0, no output
```

All three commands exited 0. No machine config was selected, so the live data tests skip. No Anam call, gate, push or pull request was run. The submitter copy remains untracked and uncommitted. The card remains doing, with items 1 and 8 open. Item 1 retains its original wording about recordings following unread logs, while the reviewed fix follows placed clips.
