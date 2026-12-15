# Hickey x Armstrong and Helland x Kleppmann, rung 3.4 (analysis.placement version 2 and the clip wave)

Written 2026-12-15 by sonnet. The Before pass comes first and was written before any code. The After pass is at the end. The lenses are Hickey x Armstrong, the standing pair, and Helland x Kleppmann, the pair for this seam: a schema that evolves while facts under the old version stay in a ledger that never rewrites.

**Read.** `CLAUDE.md`, card 3.4, card 3.3 (Q4, Q6, Q11 and the 3.2 notes on `clip_rate`, `residual_px` and `sticks_residual_us`), `docs/research/placement-facet.md`, `docs/ARCHITECTURE.md` ("Decided on rung 3.3"), `internal/propose`, `internal/wire`, `internal/align`, `internal/anam`. On the ThinkPad, read only: the Anam engine's definition code (`internal/def`) and its change-path notes, `anam_fpv`'s catalog and `scripts/scratch.sh`, and fpv's `scripts/anam_submit.py`.

**Facts that shape the design, each read from the source.**

- Anam has no first-class "must understand". The manifest has `meta`, a closed JSON Schema, and an optional `handling` block that is "what every writer and reader of the type must agree on and the schema cannot say", held and served verbatim, with one reserved key (`label`). A schema may carry `description`, which "carries words, not rules". The gate reads neither. So a must-understand rule can only be declared, in `handling` and in descriptions, and enforced by the readers. I grepped the engine for the term and found none.
- A new definition version may not change `identity_key`, `identity_template` or `time_semantics.fact_time` (`def.Guard`). The old body moves to `history/<type>.v<n>.json`. Facets under older versions stay readable because every version is held.
- The gate refuses an envelope that names any version but the current one. `anam_submit.py` reads the current version from the daemon and stamps every envelope, so after the bump every placement envelope, log or clip, travels as version 2 whether or not it uses a new field.
- A facet's `content_hash` is the SHA-256 of the canonical payload. The definition version is a column of the row and not in the hash. If admission is idempotent on content, a version 1 payload sent again under version 2 is a no-op. The scratch run is the proof, and this review does not claim it.
- 12-12 on Anam today (W 498): 20 log placements at version 1 (14 throttle-fit, 6 pack-power-on). `propose` against the live record today gives 67 unchanged (dry run, this session). Eleven clip placements on the five placed clips clear the bars and are reported and not written.

## Hickey: what is data, what is process, what is complected

**Data.** A placement is a value: a closed set of fields, each a string or an integer or a number spelled once by `wire.Num`. `rate_ppm` is an integer, so it adds no float and no new spelling rule. The definition is a value too: a JSON file in the repo, then a body in Anam's catalog. The live definition's version is a datum that `propose` reads, and what the producer may write follows from it.

**Process.** Picking the placement a recording's time rests on is a process over the data. Sending placements is another. They were close to being one: "five clip placements" reads as "the five that were picked". If the picked one is what is sent, a rerun that picks another (the fit moves a few milliseconds, a log is held) changes which identities exist, and the others have to be retired by a rule that is not about any bar. I keep them apart. Every clip placement that clears the bars and sits on a placed log is sent, because it is a measured statement about a pair, and the recording's own time rests on the best of them. Which of them a consumer uses is the consumer's call, as `placement-facet.md` already says ("choose the usable chain with the lowest known total uncertainty"). On 12-12 that is 11 placements for 5 clips, not 5. This is the one reading of the card that I changed, and the report names it for Matt.

**Where state lives.** Anam holds the definitions and the facts. The repo's `definitions/analysis.placement.json` is a draft copy until Matt approves, and a copy afterwards; it is not the only record of anything once Anam has it. Nothing new is kept by the workbench. Whether clip placements are written is read from Anam's live definition version at the start of each run, never from a flag or a constant.

**Complecting to avoid.** Adding `sticks_residual_us` to the definition and sending it for the six pack-power-on logs are two acts. Doing both in this wave would supersede six facts that the clip wave has no reason to touch, and mix a clip change with a log change in one submission, so a miscount could not be traced. The field is defined now and sent later, in a wave of its own if Matt wants it.

## Armstrong: let it crash, supervision, what fails where

- A producer facing a live definition of version 1 must not crash or write a proposal that Anam's gate would refuse. It does today what it did before: reports the clip placements and writes none. Version 2 switches them on. The decision is the live definition's, and the proposal is validated against that same definition before a byte is written, so a payload the gate would refuse stops the run on the Mac with exit 1, before anything is sent.
- The clip placements have to be retired the way log placements are (rung 3.3 Q6): the producer owns every identity it has sent and sends it again as `unplaced` with a reason when it stops applying. Without that, a clip placement that later fails a bar would stay live beside nothing. The retirement is not optional for a producer that sends them. The code that retires log placements takes a target that is a blackbox log; it grows to take a recording, with a reason per pair.
- Failure of one clip must not retire another's placements. A clip whose align result failed is held and its placements are left as they are, as for logs.
- A half-sent file converges on rerun, because Anam's hash is the memory. With 78 envelopes the submitter sends two batches of 49, which is the first time a file here is split; the second send in the scratch run is the check.

## Helland x Kleppmann: schema evolution and versioned facts

**Compatibility, both ways.** Version 2 only adds optional fields, and widens the unplaced branch's refusals by one (`rate_ppm` is not allowed beside `unplaced`). So every version 1 payload is a valid version 2 payload (backward compatible, and tested over the shapes `propose` builds). The opposite direction is the risk: a reader written for version 1 that ignores an unknown field reads a clip's offset as if it held for the whole clip, and is up to 245 ms out where a log meets the clip. A fact that is valid and wrong when read by an old reader is what must-understand is for. It is declared in `handling.must_understand`, and the only readers are ours, so the workbench reads that list and refuses a placement that carries a field it does not know. I have not built that reader, since nothing in the workbench reads clip placements until rung 4.1; the rule is written in the definition's guidance and in `placement-facet.md`, and 4.1 owns it. Named for Matt.

**Mixed versions in one type.** After the bump the ledger holds placements whose rows say version 1 (the 20 logs, never superseded) and version 2 (the 11 clips). That is how versioned facts work in an append-only ledger, and every version is held. A consumer selects by payload fields, never by the row's version, because a resend of a log placement unchanged would otherwise leave it at version 1 forever with the same meaning.

**Rolling the change out.** The order is the one the engine imposes: the definition first (Matt's approval, a daemon restart), then the writer (`propose` sees version 2 and writes the clip placements; the submitter stamps version 2), then the readers. A writer that ran before the definition would be refused by the gate, and one that ran after with a stale idea of the version would stamp wrongly, which the submitter avoids by asking the daemon. A rollback is not possible: facts are never removed and a definition version is never withdrawn. The clip placements can be retired as `unplaced`, and the definition can be superseded by a version 3. That is why the approval is a real decision and why the scratch rehearsal does the same steps as the real change: a ledger with the 12-12 facts at version 1, the catalog bumped, the daemon restarted.

**What the old facts do.** The 20 log placements are sent again in every run (Q6). Under version 2 their payloads are byte-identical, so the hash is the same, and a no-op is what I predict. The alternative would be to give them `sticks_residual_us` (six of them) and supersede those six; I do not, for the reason under Hickey.

**Unit of the new field.** `rate_ppm` is the parts per million by which the target's seconds exceed the reference's, in the sense `align.ClipPlacement.ClipRate` already has: how many seconds of the log pass for each second of the clip's clock, less one, times a million. 1.001 is 1000. A part per million is an integer at the precision anyone can measure a clip's clock, and an integer has one spelling.

## Decisions I take, and the ones I leave

Taken, each reversible in this repo: all clip placements that clear the bars are sent (11 on 12-12); log placements keep their version 1 payloads and are not given `sticks_residual_us`; `rate_ppm` is bounded to plus or minus 100000 ppm (ten per cent), which is far wider than any real clock and catches a unit mistake; `residual_px` is rounded to three decimals like the correlation; clip placements are written only when the live definition is at least version 2.

Left for Matt: the approval of the definition change, which is one-way; whether the six pack-power-on placements are to carry `sticks_residual_us`; whether the clip placements should be 5 and not 11.

---

## After pass

Written 2026-12-15 after the code and the scratch run, by sonnet, which also wrote the code. The brief asks for the pass and no other mind has read the diff, so it is a self-review and Matt should weigh it so. The lenses are the same two pairs.

**What was checked, and how.**

- The draft definition against the live version 1, structurally, in a test (`TestTheDraftIsTheLiveVersion1PlusThreeOptionalMustUnderstandFields`): same `meta` but the version, same required fields, every version 1 property unchanged, exactly three properties added and none required, the placed branch unchanged, the unplaced branch refusing one more field, `must_understand` equal to the added fields. And by Anam itself: a scratch daemon on the ThinkPad started on a catalog copy holding the draft as version 2 and version 1 in `history/`, over a ledger that already held the 67 facts of 12-12 at version 1. It admitted the catalog (`def.Guard` passed, so identity and fact time are unchanged) and served `current: 2, versions: [1, 2]` with `handling.must_understand` intact.
- The gate on the probes Anam itself answered, on the scratch record: an unplaced placement with `rate_ppm` is refused (`oneOf` fails), a rate of 200000 is refused (`maximum`), an undeclared field is refused, and a version 1 envelope is refused after the bump ("shaped to v1, analysis.placement is v2").
- Backward compatibility, on the real files: the file the real record holds, sent again after the bump through the real submitter (which stamps version 2 on its placements), was 67 no-ops and the watermark did not move. So a version 1 payload under a version 2 envelope is a no-op, which the Before pass could only predict.
- The wave: the proposal against the scratch record at version 2 predicted 11 new placements and 67 unchanged, and the first send admitted 11 and gave 67 no-ops; the second send was 78 no-ops; a dry run after it said 78 unchanged. The 67 old lines are byte-identical to the file the real record holds and in the same order.
- Against the real record, read only: the new binary gives the same 67 unchanged lines as before and reports the 11 clip placements as "not written: the live analysis.placement is version 1", so merging the code changes nothing until Matt approves.

**Hickey.** The pick and the send stayed apart in the data: the recording's time still rests on one placement and each placement is its own fact. They are still not apart in the code. `bestClipPlacement` judges every pair, fills the report, records why a pair was held, and picks the best, which was already so and now does one more thing. I left it, because splitting it moves a stable function for no change in behaviour, and I name it here. One real fix came out of writing it: a clip placement's report status first said "not written" for all, and was then correct for none once version 2 was live; it is now set after the best is known.

**Armstrong.** Each way a clip placement can stop applying has a test and a reason code: a bar fails (`below-threshold`), align no longer gives the pair (`no-partner`), the log it rests on is not placed (`reference-not-placed`), the clip as a whole is unplaced (align's own reason), the file is gone (`evidence-missing`), and the file failed to read (left as it is and listed `not-judged`). Retiring twice is a no-op. Nothing crashes where it can be held. Two paths are not tested: an `ffprobe` that fails on a clip whose other pairs were held (it is a retryable failure, so nothing is written, which the existing test of a failed probe covers, but not together with a held pair), and a second clip method, since only `gyro-motion-fit` exists.

**Helland x Kleppmann.** Three things the pass could only guess are now measured. Mixed versions in one type work: the ledger holds the 20 log placements and the 11 clip placements, and the producer, the reader and the gate all agree on the payloads. The one place the versions meet is the gate's refusal of a stale envelope, which means anything that caches the version and sends after the bump breaks that moment. `anam_submit.py` asks the daemon each time, so it does not. Whether any other writer of `analysis.placement` exists is not known to me; the importers file allows only `fpv-analysis`, and `anam_measure.py` no longer writes the type. Not checked: the version recorded on each facet's row (the timeline does not return it), and the bytes of the proposal on amd64.

**Left for Matt, and not built.** The reader-side rule. `handling.must_understand` is a declaration, and nothing in the workbench reads clip placements yet, so nothing enforces it. Rung 4.1 is the first reader and should refuse a placement that carries a listed field it does not know. The approval itself is one-way, as above.

## After pass, second round (2026-12-15, after the Opus review of PR #19 and Matt's answers)

Written by sonnet again. The Opus review found things the first After pass missed, and Matt answered the open questions. Where this section differs from the passes above, this section stands, and the passes above are left as they were written.

**Matt's answers.** Version 2 goes live after these fixes, with only `rate_ppm` must-understand, which narrows card 3.4's "marked must-understand"; all eleven clip placements are sent; `sticks_residual_us` is not added to the six pack-power-on placements now, and goes with the next change that touches them. Recorded in `ARCHITECTURE.md`, "Decided on rung 3.4".

**What the first After pass got wrong.**
- It put the reader-side must-understand rule on rung 4.1. Rung 4.1 reads the workbench's own placements, not Anam's. The first reader of Anam's placements is rung 5.1's snapshot, or rung 4.2's `explain` if that reads them first. The rule is stated as strict decoding there (unknown fields an error, versions 1 and 2 only) and noted on both cards.
- It marked all three fields must-understand. Only the rate changes how an offset must be read, so only `/rate_ppm` is marked now, as a JSON Pointer like `identity_key`. The format takes it: a scratch daemon admitted the catalog and serves `handling.must_understand` as written.
- It left a clip placement open to a supersession on every run on another machine, since the fit is not bit-identical. A placement Anam holds now stands when the new fit agrees (offset within the held uncertainty, uncertainty within 20 per cent, correlation within 0.01, picture residual within 0.02 px, the same rate), and the recording's time follows the placement its note names.
- It reported "written" for a placement before the clip's container was read, and in a dry run. The report now says "proposed", and "not proposed" when ffprobe failed.
- It sent `rate_ppm` when the rate was assumed, against the definition's own words. It is left out then.
- It wrote clip placements for any version from 2 up. Only version 2 is known.
- It dropped a gone clip from `stale_synced` by not recording the retirement of a recording. It is listed again.
- The test that said "stays the same bytes" compared decoded values. It now compares canonical hashes, for a throttle-fit and a pack-power-on log, under both versions.

**Helland x Kleppmann, again.** A tolerance is a statement about how far a reading can move before it is another reading. Putting it in the `Bars` table, beside the ceilings, makes it one place that a later change can find. The tolerances are set on one session, 12-12, and no test yet checks them against a second machine's fit, so they are provisional, as the ceilings are.
