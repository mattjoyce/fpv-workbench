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

(written after the code, below)
