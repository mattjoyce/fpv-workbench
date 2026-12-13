# How fpv-workbench should read Anam (rung 2.15)

Research, 2026-12-12. Read-only on anam and fpv. Nothing was committed and the live daemon was not called.

## Which anam checkout is current

Citations to anam below are to commit `1cfaf62`, GitHub's HEAD for `mattjoyce/anam` (`git ls-remote origin HEAD`, 2026-11-16 23:16 +1100). Neither local checkout is at it.

| Path | HEAD | State |
|---|---|---|
| `/Volumes/Projects/anam` | `f95e80e`, 2026-11-07, detached | 14 commits behind GitHub. It holds the object `1cfaf62`, so the tree was read with `git show` and `git archive` from there. `internal/client/client.go`, `internal/api`, `internal/read` and `openapi.yaml` are identical at both commits (empty `git diff --stat`). |
| `~/Projects/anam` | `3e30fd3`, 2026-10-22, branch `query-bug-container-pointer` | Older still (505 commits against 840). It does not hold `1cfaf62`. Its `client.go` differs. Not used. |

Tags. `git tag` is empty in `/Volumes/Projects/anam` and `git ls-remote --tags origin` printed nothing, so anam has no tags. Its version is `v0.<commit-count>-<short-hash>`, injected by ldflags (`AGENTS.md:114-117`), which is not semver and not a tag.

Public packages. Every Go package is under `cmd/` or `internal/` (listing of `git ls-tree` at `1cfaf62`). There is no non-`internal` importable package. `go.mod:1` is `module github.com/mattjoyce/anam`, go 1.25.0.

## 1. What `internal/client` does

File `internal/client/client.go`, 349 lines, plus a 64-line test.

**Public surface.** `Client` (`:29-39`), `New(server, tokenFile, timeout, margin, maxBody)` (`:45-58`), `Server()` (`:61`), the error type `Error{Server, Status, Message, Code, TooLarge}` (`:163-173`), and one method per route the CLI uses.

| Method | Route | Line |
|---|---|---|
| `Status` | GET /v1/status | 64 |
| `Timeline` | GET /v1/timeline | 176 |
| `Publish` | POST /v1/receipts | 184 |
| `Query`, `QueryCatalogue` | POST, GET /v1/query | 192, 200 |
| `Changes` | GET /v1/changes | 207 |
| `Receipts`, `Receipt`, `ReceiptPage`, `VerifyReceipt` | /v1/receipts... | 214, 226, 263, 275 |
| `Checkpoints`, `Mint` | GET, POST /v1/checkpoints | 282, 290 |
| `Projections`, `Projection`, `RegisterProjection` | /v1/projections | 304, 312, 324 |
| `Hold`, `ReleaseHold` | POST, DELETE /v1/hold | 331, 338 |
| `Coverage` | GET /v1/coverage | 345 |

Not in it. There is no function for `GET /healthz` and none for `GET /v1/definitions` or `/v1/definitions/{type}` (`grep -i definition client.go` finds nothing). `Projection` reads a projection template, which is a different thing from a type's definition.

**Dependencies.** Three internal imports (`:19-21`) are `internal/api` (the wire types), `internal/frame` and `internal/token`. Resolved with `go list -deps ./internal/client` on a `git archive` of `1cfaf62`, they reach 63 non-standard-library packages.

- Anam packages (12) are `api`, `frame`, `token`, `safepath`, `def`, `fold`, `query`, `receipt`, `facet`, `clock`, `store/ledger`, and `client` itself.
- The chain that matters is `client -> api -> fold -> store/ledger -> modernc.org/sqlite`. `fold` imports `store/ledger` (fold imports list), and `ledger` imports `modernc.org/sqlite`. `api` also imports `query` (which imports `tarski`) and `def` arrives through `frame` (which imports `jsonschema/v6`).
- Third-party modules that get built are `modernc.org/sqlite` and 25 `modernc.org/libc` packages, `santhosh-tekuri/jsonschema/v6`, `mattjoyce/tarski`, `google/uuid` (through `facet`), `golang.org/x/text` (12 packages), `golang.org/x/sys`, `go-humanize`, `go-isatty`, `go-strftime`, `bigfft`, `mathutil` and `memory`.
- Non-test line counts of what it pulls in include `api` 992, `def` 2763, `query` 1507, `ledger` 1457, `facet` 657, `fold` 608.

So `internal/client` is not a leaf. It cannot be lifted out as it stands.

**How the token is sent.** `New` reads the file through `token.Read` (`:50-56`). That function (`internal/token/token.go:25-41`) opens it with `safepath.Open`, reads at most 4 KiB, trims it, and refuses one under 32 characters (`ErrWeak`, `:15-21`). `do` sets `Authorization: Bearer <token>` when a token is held (`:99-101`). An empty `tokenFile` is allowed for a loopback daemon with no token (`:41-43`). The error messages name the server and sometimes the file path, and never the token (`token.go:23-24`; `client.go:142-144`). The daemon also accepts the token as a basic-auth password (`openapi.yaml:10-14`), which the client does not use.

**Timeouts.** Every call is under `context.WithTimeout(ctx, timeout+margin)` (`:76`). It sends the request's own deadline as the `Anam-Timeout` header (`:98`). The daemon works to the shorter of that and its own timeout (`internal/daemon/api.go:412-425`). Defaults are a 5 s daemon timeout (`internal/config/config.go:355-357`), a 10 s network margin and a 64 MiB read bound on the client (`internal/config/limits.go:139-143`). The header name is an invariant that both ends spell alike (`:24-26`, `AGENTS.md:151-155`).

**Errors.** There is one error type, `*Error` (`:163-173`). It is returned for a non-2xx answer with a body that decodes as `api.Error` (`:154-158`), and carries `Code` (`result_too_large`, `cursor_invalid`) and `TooLarge` (`internal/api/api.go:12-43`). Everything a workbench would want to tell apart is a plain `fmt.Errorf` string and not a type.

| Condition | What the client returns | Line |
|---|---|---|
| Daemon unreachable | `fmt.Errorf("server %s unreachable: %w")` | 113 |
| Deadline | `fmt.Errorf("server %s: no answer within %s")`, the `context.DeadlineExceeded` is not wrapped | 106 |
| 401 with no token held | `fmt.Errorf("... wants a token ...")` | 141-143 |
| 401 with a token | `fmt.Errorf("... refused the token ...")` | 144 |
| 404 with no error body | `fmt.Errorf("... older build than this CLI?")` | 145-149 |
| Any other non-2xx | `*Error` | 156-158 |
| Answer over `maxBody` | `fmt.Errorf("... answered more than %d MB; narrow the read")` | 120-123 |

So even the anam client does not give card 2.15 its "typed errors for Anam not answering, token missing or refused". A caller would match strings or wrap it. Any option has to add those types.

**Reads and writes.** Reads are `Status`, `Timeline`, `Changes`, `Coverage`, `Receipts`, `Receipt`, `ReceiptPage`, `VerifyReceipt`, `Projections`, `Projection`, `Checkpoints`, `QueryCatalogue`, and `Query` (a POST that only reads, and files a receipt). Writes are `Mint`, `RegisterProjection`, `Hold` and `ReleaseHold`. Roles in `internal/daemon/api.go:70-105`. Reads open to any role, the rest to the operator (the importers' writes, `POST /v1/envelopes` and the like, have no client method. Importers submit from Python, `docs/IMPORTERS.md:160`).

**Paging.** `Timeline` does no paging (`:176-180`). It decodes into `api.Timeline`, which has no `page`, `receipt_hash` or `receipt` field (`internal/api/timeline.go:33-57`). Only the receipt calls page. `Receipt` follows every `next_cursor` and joins the pages (`:226-258`), and `ReceiptPage` reads one (`:263-271`). A bad cursor is a 400 with `code: cursor_invalid` (`internal/daemon/api.go:467-468`). One consequence is worth keeping in mind. If a token is one that records its reads (below), `Client.Timeline` would get a first page back and drop the paging fields, so a caller would see a short list and no error.

## 2. The reads fpv-workbench needs, and the three open questions

The 2.1 interface is `Reader.ReadSnapshot(ctx, sessionID) (Snapshot, error)` (`internal/session/session.go:10-14`). Its comment gives the adapter the selection, "including indirectly related facts, and pagination". A `Snapshot` is a session id, a `uint64` W, and `[]Fact{Type, Payload string}` (`:17-35`).

Anam cannot select by payload on the timeline. A timeline read narrows by fact-time (`from`, inclusive, and `to`, exclusive) and by `type`, which is an exact type or a prefix ending in a dot (`openapi.yaml:1355-1385`, `docs/API.md:49-54`). The legacy explorer does the session join in Python after one read per type (`legacy/explorer/server.py:58-99`, reads at `:36-47`). It finds flights by `session_id`, events by `flight_id`, recordings by `session_id` or a flight's `recordings[].recording_id`, blackbox logs by `arms[].log_id`, and radio logs by a time window around the session. The adapter will hold that join with either option, since it is domain knowledge and not client code.

### The mapping

| Need | `/v1` endpoint | anam `internal/client` function |
|---|---|---|
| Is Anam up (doctor, `status`) | `GET /healthz`, no token. 200 `ready`, 503 `not ready` (`daemon.go:342, 352-364`, `openapi.yaml:36-53`) | none |
| W, subject, daemon version, last write per source (doctor, "Anam unknown" column) | `GET /v1/status` (`openapi.yaml:67-95`, `internal/api/api.go:46-68`) | `Status` (`:64`) |
| A session's facts by type over a window | `GET /v1/timeline?zone=&type=&from=&to=&w=` (`openapi.yaml:96-158`) | `Timeline` (`:176`), with the paging caveat above |
| One snapshot across several reads | the same, with `w=<W>` on every read after the first (`internal/read/knowledge.go:26-51`) | `Timeline` with `TimelineQuery.W` (`internal/api/timeline.go:17`) |
| Facts when the token records its reads | `GET /v1/timeline?projection=...`, then `GET /v1/receipts/{hash}?cursor=` | `Receipt`, `ReceiptPage` |
| Which types exist and their current version | `GET /v1/definitions` (`openapi.yaml:973-1025`, `internal/daemon/definitions.go:145-164`) | none |
| A type's definition (schema, identity, fact-time rule) for `propose` | `GET /v1/definitions/{type}` and `/{version}` (`openapi.yaml:1026-1061`, `definitions.go:168-198`). The body is the published manifest verbatim. 404 for an unknown type. | none |
| Counts per type, to say what the record holds | `GET /v1/coverage` | `Coverage` (`:345`) |

Details a reader needs.

- `zone` is required on a timeline read. A request without it is a 400 (`internal/read/timeline.go:43-46`), and `Local` is refused (`:57-61`). Send an IANA name or `UTC`.
- A timeline answer carries `w`, `live`, `shown`, `canonical` and `entries` (`internal/api/timeline.go:33-57`). Each entry is `facet_id, type, fact_time, series, source, source_ref, status, classification, content_hash, payload` (`internal/fold/value.go:35-46`). The payload reaches the client as held, with no HTML escaping (`internal/daemon/api.go:512-521`).
- The timeline returns live facets only. `State.Live()` is admitted or endorsed (`internal/fold/fold.go:35-38`). Superseded, tombstoned and rejected are not in the read (`openapi.yaml:103`). So "keep only admitted entries" (card 2.15) keeps every entry a plain read returns, except an `endorsed` one, which would be dropped. Whether fpv's record has any endorsed facet is not known here. The safer rule is to keep `admitted` and `endorsed`, and to fail on a status outside the five the fold knows (`internal/facet/facet.go:73-82`).
- The recorded fixture from rung 2.1, `internal/session/testdata/timeline.json`, is not shaped like the real thing. It has no `facet_id`, `fact_time` or `source`, and its second entry has status `retracted`, which is not an Anam status (the word is `tombstoned`, and a tombstoned facet would not appear in a live read at all). The test passes because it only reads `type`, `status` and `payload`. 2.15 should add a fixture cut from a real answer.
- Whether the fpv reader token records its reads is not known from the files I was allowed to read. The legacy reader sends no projection (`server.py:36-43`), and the daemon answers a recording token's read with 400 unless it names a projection (`internal/policy/reads.go:25-38`, `internal/daemon/api.go:354-358`). So the legacy reader working at all says the `reader` token reads plainly. The adapter should still check each answer for `page.next_cursor` and for `receipt_hash`, and fail if it finds either and cannot follow.

### Question 1. Does `/v1/timeline` page its answers, and how

**No.** A plain timeline read answers whole or not at all.

- The daemon bounds a read by `max_read_bytes`, default 512 KiB (`internal/config/config.go:370-373`), measured over the entries encoded as sent, whole facets only (`docs/API.md:66-76`). Over it, the answer is 413 with `code: result_too_large` and a `too_large` block, `matched`, `bytes`, `max_bytes`, and `narrow`, the parameters still unused (`internal/api/api.go:25-43`; `internal/daemon/api.go:375-380`; `docs/API.md:70-72`). Its default comment says "a month of every type is under it; the whole record, at 12.8 MB on 2026-10-11, is not".
- Paging exists only for reads that are filed as receipts. `POST /v1/receipts` files the whole value and answers a first page with `page{offset, returned_count, total_count, next_cursor}`. `GET /v1/receipts/{hash}?cursor=` reads the rest. A page is whole facets, as many as fit the byte bound, cut from the one filed value, so walking the cursors returns exactly the receipt's facet ids whatever Anam has learned since (`docs/API.md:78-100`). The cursor is opaque and checked, and a wrong one is 400 `cursor_invalid` with no signing key (`:87-90`). A timeline read made with a recording token is answered the same way (`docs/API.md:164-176`, `openapi.yaml:112-119`).
- The legacy reader makes one unwindowed read per type (`server.py:36-47`) and has no 413 handling. It works only while each type stays under the bound, or if the fpv daemon was configured with a larger one. That config was not read.

What it means for the reader. Read by type and by a fact-time window, all at one `w`, and on a 413 split the window in half and read both halves (from inclusive and to exclusive make a clean partition). A single facet over the bound cannot be split, and that is an error. If an answer ever carries `page.next_cursor`, follow it or fail. Never return a short list.

### Question 2. Does Anam decide a resend is unchanged by bytes or by JSON value

**By the SHA-256 of a canonical form, which is neither raw bytes nor parsed values.**

- The gate canonicalises the payload (`internal/gate/commit.go:233`) and hashes the canonical bytes (`:239`, `internal/facet/payload.go:77-80`). An envelope for a facet that already exists is a no-op when the stored `ContentHash` equals the new one (`commit.go:379-380`), and a supersession, with the version plus one, when it differs (`:381-386`).
- Canonical form (`internal/facet/payload.go:42-71, 82-144`) sorts object keys by byte order, drops whitespace, and re-encodes strings without HTML escaping, so `"é"` and `"é"` agree. Numbers are kept as the lexeme the source wrote (`json.Number`, `:55-56`, `:92-93`, doc `:42-52`).
- So key order, whitespace and string escapes do not make a new version. A number spelled differently does. Python writing `5.0` and Go writing `5` is a changed payload, and Anam will supersede, even though the values are equal. `1.50` against `1.5` likewise.
- The comment on `OutcomeNoOp` says "byte for byte" (`internal/gate/gate.go:173`). That is loose. It is byte for byte after canonicalisation.
- What a read returns is the canonical bytes (`internal/fold/value.go:60`, `internal/daemon/api.go:512-521`), so the workbench can compare its own canonicalised proposal to what Anam holds and predict no-op against supersede. That needs about 60 lines in Go (keys sorted, `UseNumber`, no HTML escaping). It does not need Anam's code.

For card 3.3. The Go producer should print each number in the same spelling the existing facts already have, or the first run will supersede every float. That is a decision for 3.3. Parity with `analysis.jsonl` should be compared in canonical form and the number spellings listed.

### Question 3. Does the flight-event definition enforce an id pattern

**Not answered from the source I was allowed to read.** The definition file is not in anam or in fpv-workbench.

- What is established. A definition's `schema` is standard JSON Schema 2020-12 compiled by `santhosh-tekuri/jsonschema/v6` (`internal/def/schema.go:12-59`). It is closed, and nothing stops a definition from declaring `pattern` on `id`. The gate refuses a payload that fails the schema, and `POST /v1/entry` answers 422 with the gate's reasons (`docs/API.md:41-44`). A type may also declare an `identity_template` that composes the id from other fields, and the gate refuses a payload whose id disagrees (`internal/def/def.go:148-153`, `internal/def/idtemplate.go:16-48`).
- What the record says. The fpv skill lists a bad pattern among the reasons a batch is refused (`/Volumes/Projects/fpv/.claude/skills/anam-fpv/SKILL.md:130`). It gives the event id form as `event:<date>-pack-<n>-<slug>` (`:74`). The 1.4 review calls it "the Anam id pattern" and says it "carries the pack number" (`reviews/luminary-ladder-2026-12-12/review.md:84`), which reads as if it were known to be a pattern. I could not confirm it.
- The file is `~/Projects/anam_fpv/definitions/activity.flight-event.json` (SKILL.md:89). That path was outside what this task allowed. One command settles it (`jq '.schema.properties.id' <that file>`). The live reader can settle it too, because `GET /v1/definitions/activity.flight-event` serves the same manifest (`definitions.go:168-198`), so 2.15's own test could print `schema.properties.id`.
- Practical position until then. Treat the id form as enforced. Q3's second form (`event:<date>-<log 12 hex>-<offset ms>`) needs the pattern to allow it, and `propose` validates every payload against the live definition anyway (card 2.15, card 3.3), so a wrong guess is caught before anything is sent.

## 3. The options

### Option A, an export from anam

**Shape.** A new public package in anam, written to be a leaf. It is a new package and not a move. Lifting `internal/client` would bring the whole chain in section 1, 63 packages including SQLite.

**What it would hold.** A stdlib-only client and its own wire types for exactly the reads above.

- `New`, `Do` with the bearer token, `Anam-Timeout`, the response bound and typed errors (about 130 lines, from `client.go:24-173`).
- Wire types copied as plain structs with string fields where anam uses `facet.Type` and `facet.Status`, and `json.RawMessage` for payloads and frames. These are `Status`, `Timeline` (with `Entry`, `Page`, `receipt_hash`), `Error`, `TooLarge`, `Definitions` and `DefinitionSummary` (from `internal/api/api.go`, `timeline.go`, `receipt.go`, `importers.go`). About 120 lines.
- Token file read without `safepath` (`token.go` is 41 lines, `safepath` 98).
- New methods for healthz and definitions.
- My estimate is 350 to 450 lines plus 200 lines of tests. This is not measured.

**Why it cannot be a move.** `internal/api` imports `fold`, `frame`, `query`, `receipt` and `facet` (`api/*.go` import lists), and `facet` imports `google/uuid`. A package that re-exports `api` types is not stdlib only. A copy of the wire types therefore has to live in the public package, which gives anam two definitions of one shape. The drift guard is already half there. `internal/daemon/openapi_test.go` holds `openapi.yaml` to the mux and decodes every example into its `internal/api` type (`docs/API.md:6-11`), and it could decode them into the public types too.

**Where it lives, and the tags.** Anam has no tags and builds a `v0.<count>-<hash>` string (`AGENTS.md:114-117`). There are two shapes.

1. **A package in the anam module**, for example `github.com/mattjoyce/anam/anamclient`. A tag would then tag the whole of anam, every service release. I tested the build side. A stdlib-only package in a scratch copy of the anam tree, required from a scratch module through `replace`, built with only the one `require` line and no SQLite in the build (`go build` and `go list -deps` both clean). A fetched tag also writes go.sum lines for anam's `go.mod`. That part was not tested.
2. **A separate module**, either a nested `go.mod` in the anam repo with prefixed tags (`anamclient/v0.1.0`) or a new repo. Matt already runs this pattern. Anam requires `mattjoyce/ashlar v0.4.0` and `mattjoyce/tarski v0.3.2` as tagged modules (`go.mod:5-6`), and fpv-workbench already requires `ashlar v0.4.0` (`go.mod`). A nested module keeps the tags independent of anam's release string and keeps the leaf property checkable, because its own `go.mod` would list no requirements.

**Effect on anam.** None on the daemon. `internal/client` and `internal/api` stay. The CLI could move onto the public package later, which would remove the duplicate types, but that is optional and a larger change. Anam's gate (`AGENTS.md:119-131`) applies, with a new package for gofmt, lint, gosec, race tests and exported-name doc comments (`AGENTS.md:76-79`). A public API is a promise, so a breaking change to it needs a version bump.

**For.** One client for every Go consumer, written once. The reader's drift guard sits next to the daemon, in the test that already checks the spec.

**Against.** It is work in another repo, on another board, before 2.15 can finish. It has to be designed (what is exported, the tag scheme), and nothing in this record says Matt has chosen it. There is one outside Go consumer. The only other caller of `internal/client` in anam is its own CLI (`internal/app/app.go`, from `git grep` at `1cfaf62`), and its importers are Python. Rung 2.4 is blocked by 2.15, so waiting on it holds `status` and `doctor`.

### Option B, a small `/v1` reader in fpv-workbench

**Shape.** One adapter package, `internal/anam` for example, that implements `session.Reader` with `net/http` and `encoding/json`, behind the interface 2.1 already fixed. No new module in `go.mod`.

**Size (my estimate, not measured).** About 250 lines of code for the HTTP layer, the typed errors, healthz, status, windowed timeline with `w` pinned and 413 splitting, the cursor follow, definitions, and token loading. About 200 lines of tests with `httptest`. The session join (flights by session id and so on) is not counted, because Option A needs it too.

**What it duplicates from anam.** `do` and `failure` (`client.go:73-173`, about 100 lines), the `Anam-Timeout` header (`:26`), the token read and its 32 character floor (`token.go:15-41`), and the wire shapes it uses (`Status`, `Timeline`, `Entry`, `Page`, `Error`, `TooLarge`, `DefinitionSummary`). It does not copy any of the 63 dependencies. It needs three typed errors anam's client does not have (unreachable or timed out, token missing or refused, unexpected answer), which it would add under either option.

**Drift risk.** Low to moderate.

- The surface is small, read-only and versioned as `/v1`. Go ignores unknown JSON fields, so added fields are tolerated, which is what card 2.15 asks for.
- Anam changes quickly. A 2026-10-22 change made a recording token's timeline read require a projection and answer in pages (`docs/API.md:164-176`). The adapter handles that by checking `page` and `receipt_hash` on every answer and failing when it cannot follow.
- Controls. (1) A recorded fixture cut from a real answer, not the invented one. (2) The live test the card asks for, which skips when Anam is not reachable, and which can also fetch `GET /v1/openapi.yaml` (no token needed, `openapi.yaml:54-66`) and check that every path and parameter the adapter uses is still in it. (3) `doctor` reports the daemon's `version` from `/v1/status`.

### Option C, others

- **C1, a separate module that Matt owns**, in the style of ashlar and tarski, holding the stdlib-only client, and anam adopting it later. This is Option A with the home in a new repo. It is the cleanest end state and the one to aim for if a second Go consumer appears.
- **C2, generate a client from `openapi.yaml`.** The spec is hand-written, describes every route with its roles and parameters, and is held to the mux by a test (`openapi.yaml:2-5`). It is 103 KB. A generator adds a toolchain and generated code to a 250 line problem. Not recommended.
- **C3, shell out to the `anam` CLI.** The CLI talks to the daemon when `ANAM_SERVER` is set, but it needs the binary on every machine (the Mac too) and its output is not a versioned contract. Not recommended.
- **C4, copy `internal/client` and `internal/api` into the workbench.** It would drag the 63 packages, or require a hand cut of them. Worse than B. Not recommended.

## 4. Recommendation

**Build Option B for 2.15 now, behind the 2.1 interface, and file the anam card for the leaf module as a later swap.**

1. **The card's own test fails today.** The 2.15 card says to use the anam export only if it is a leaf package with tagged versions. No export exists, anam has no tags, and `internal/client` is not a leaf (63 packages, SQLite included, section 1). Nothing can be pinned in `go.mod` now.
2. **The anam client would not finish the job anyway.** It has no definitions or health call, it drops paging fields on a timeline answer, and it has no typed errors for down or refused (section 1). The adapter would still need roughly the same new code.
3. **Reuse is still real.** B reuses anam's contract and not its code. It takes its wire shapes, the `Anam-Timeout` header, the 32 character token floor, the 413 `narrow` list and the openapi check. Because the workbench defines the reader where it is used (`CLAUDE.md:11`, review `review.md:44`), swapping B for a tagged export later changes one adapter and nothing else. That is the property rung 1.4 designed for, and it costs 250 lines to keep.
4. **It unblocks 2.4 and 3.3 and 4.2.** Rung 2.4 (`status`, `doctor`) needs a reader for its Anam column, and 3.3 and 4.2 need live definitions.

The draft card below is for the day Matt wants A or C1.

## Draft card for the anam board (not filed)

**Title.** A leaf Go package to read a daemon, with tagged versions

**Why.** When another Go program needs to read the daemon (today fpv-workbench), I want to import one small package, so I do not have to copy `internal/client` or write a second client against `/v1`. `internal/client` cannot be imported from another module, and it is not a leaf. It reaches 63 packages including SQLite (`go list -deps ./internal/client`), through `internal/api` and `fold`. fpv-workbench's card 2.15 will use an export only if it is stdlib only, has no ledger, SQLite or daemon code behind it, and is tagged. Until one exists it ships its own 250 line reader.

**Done when.**
- A package, in its own nested module or repo so its `go.mod` has no requirements, imports only the standard library, and `go list -deps` of it shows no anam `internal` package and no third-party module.
- It has `New` (server, token file or token, timeout, margin, response bound), `Status`, `Health`, `Timeline` that follows `page.next_cursor` or says it could not, `Definitions` and `Definition(type, version)`, `Coverage`, and typed errors for unreachable or timed out, token missing, token refused, a 413 with its `too_large.narrow`, and `cursor_invalid`.
- Its wire types are its own structs, and `internal/daemon/openapi_test.go` decodes every example into them as well as into `internal/api`, so the two cannot drift.
- Its tests run against an `httptest` server with answers cut from the daemon's own examples, plus one against a real daemon opened in the test.
- It is tagged `v0.1.0` and the tag scheme is written in `AGENTS.md` beside the `v0.<count>-<hash>` build string.
- `scripts/check.sh` is green.
- fpv-workbench's card 2.15 narrative records the swap.

## What blocks either option

- **Q3 (the id pattern) is open.** It needs one read of `activity.flight-event.json` in `anam_fpv`, or a `GET /v1/definitions/activity.flight-event`. It blocks neither build. It blocks the choice of event id form at 4.2.
- **Does the fpv `reader` token record its reads?** The files I could read suggest not (above). The importers file settles it. It affects only whether the adapter's cursor path is ever used.
- **The fpv daemon's `max_read_bytes`** is not known. It decides how often the 413 split runs.
- **Where the session join lives and which types it reads.** The 2.1 interface leaves selection to the adapter. It is a decision for the DA, not one this research makes (it is domain code under either option). A reasonable cut is the adapter reading by type and window at one W, and a separate pure function doing the join.
- **The 2.1 fixture is not realistic** (no `facet_id`, a `retracted` status that Anam never emits). It should be replaced with a cut of a real answer when 2.15 starts.
- **Local anam checkouts are stale.** Neither is at GitHub's HEAD. If anyone reads `/Volumes/Projects/anam` from the working tree, they see `f95e80e`. The client and API are the same at both, so this changes no conclusion here.

## Addendum, a second read of the same question

When I went to write this file it was already here, written earlier by a pass I did not run. I did not overwrite it. I read it, rechecked its main claims against anam at `1cfaf62`, and add only what it lacks. Paths and line numbers below are anam's at `1cfaf62`, and the files cited are byte-identical at `f95e80e` (the NAS checkout), per `git diff --stat f95e80e 1cfaf62` over `internal/client`, `internal/api`, `internal/daemon`, `internal/serve`, `docs/API.md`, `go.mod` and `go.sum`, which showed one 10-line test file and nothing else.

### Where I agree

- The closure count holds. `go list -deps ./internal/client` gives 63 packages outside the standard library, 12 of anam's and 51 third-party, including `modernc.org/sqlite`, `jsonschema/v6`, `tarski` and `uuid`.
- The edge that carries SQLite is `fold` to `store/ledger`, and `fold` uses it only for `ledger.Watermark`, `ledger.VersionRef` and the `Ledger` interface (`internal/fold/read.go:9-19`, `internal/fold/asof.go:8,27`).
- The client has no definitions call, no healthz call, no paging on `Timeline`, and untyped errors for unreachable, deadline and 401 (`internal/client/client.go:105-113,138-149`).
- Anam has no tags (`git tag` is empty, `git ls-remote --tags origin` prints nothing).
- My reading of the no-op rule matches question 2. The gate compares content hashes (`internal/gate/commit.go:379`), the hash is over canonical bytes (`internal/facet/payload.go:73-77`), and numbers keep their written spelling (`payload.go:52`).
- I reach the same recommendation, Option B now behind the 2.1 interface.

### Added, what the export would cost a consumer

I built two throwaway programs from a `git archive` of `1cfaf62`, one importing `internal/client` and calling `Status`, one using only `net/http` and `encoding/json` to do the same GET. Go 1.27.3, darwin/arm64.

| Program | Binary | Packages in `go list -deps` |
|---|---|---|
| imports `internal/client` | 16,417,698 bytes | 272 |
| standard library only | 9,375,218 bytes | 197 |

So reusing the client as it stands adds about 7.0 MB and 75 packages to a binary that needs six GET calls. That is the measured cost of the aliasing shortcut (a public package that re-exports `internal/api` types), which would be short to write and fails the leaf test for the same reason as the move. Scratch files are still in `/tmp` (`anam-probe.8jYqAo`, `probe-internal-client`, `probe-std`, `anam-probe-dir`). My attempt to delete them was refused by the permission layer, so they are left for you to remove. Nothing was written inside `/Volumes/Projects/anam`; its `git status` shows only the untracked `anam-project.html` that was there before.

### Added, a sibling that already chose B

`/Volumes/Projects/anam-mcp` (GitHub `mattjoyce/anam-mcp`, public) is a Go module by the same author that reads the same daemon. It does not import anam. Its `AGENTS.md:3-6` says the contract is `docs/API.md`, a tool that needs more is a change to anam first recorded in `docs/API-GAPS.md`, and the adapter has "no imports from Anam's `internal/`". It carries its own client, `internal/anam/client.go` (330 lines, with `Anam-Timeout`, a bearer token, a `*Error` with `Code` and `TooLarge`, and an `ErrUnreachable` sentinel at `:37`) and `internal/anam/types.go` (532 lines, "mirror the anam repo's internal/api package field for field", `types.go:9-12`).

Two things follow. B is the pattern this estate already uses, so it is not an exception to explain. And it shows what A would pay back. There would then be three Go readers of one wire (anam's CLI, anam-mcp and fpv-workbench), and anam-mcp's 862 lines are the duplicate that a published leaf module would retire. That is the real argument for the draft card above, and it is a reason to file it for later, not a reason to wait for it.

### Added, why a move is riskier than a copy

If anam ever publishes a reader, it should copy the wire shapes and not move them out of `fold`, `frame` and `receipt`. `fold.Entry` has a JSON form pinned by checkpoint hashes (`internal/fold/value.go:32-34`, the comment says the field is omitted when empty so that hashes do not move). `frame.Frame` has unexported `bytes` and `hash` fields that its hashing relies on (`internal/frame/frame.go:32-38`), and `frame.Join`, which the client calls for paged receipts (`client.go:250`), is in the same package as code that depends on `def` (`frame.go:51,82`). A shared leaf type would sit under hash-sensitive code. A copy guarded by the spec test, as the draft card says, is the safer route.

### Added, three things for `doctor` and `status`

1. **Check the subject.** `/v1/status` carries `subject` and, until a later release removes it, `person` with the same value (`internal/api/api.go:49-53`). The writer already refuses any daemon whose subject is not `matt-fpv` (`fpv:scripts/anam_submit.py:40,118-123`), and the skill warns that the shell's `ANAM_SERVER` points at a different record (`fpv:.claude/skills/anam-fpv/SKILL.md:31-32`). `doctor` should read `subject`, fall back to `person`, and fail on a mismatch. That one check also catches a wrong URL.
2. **Healthz is already probed.** The workbench's config check calls `/healthz` with a three second limit (`internal/config/check.go:99`), so `doctor`'s Anam row is that call plus `GET /v1/status` with the reader token. A 401 or 403 there is the "token refused" case, and a 200 on healthz with a refused status call says the daemon is up and the token is wrong.
3. **The token default is a path, not a secret.** `internal/config/load.go:81` defaults to `~/.config/secrets/anam_fpv/reader.token`. I did not read that file or any other token.

### Added, what the facts look like, for the interface

I read only fpv's own facts files, `anam/facts/*.jsonl` and `anam/out/*/*.jsonl`, not the daemon.

- **A placement is not an Anam type.** It is the `at` and `timing` of three types, `activity.flight.betaflight`, `activity.flight.edgetx` and `media.recording`. In the 12-12 output `timing` holds `basis` (`synced`) and a free-text `note` for the blackbox and clip facts, and is null on the radio logs. There is no numeric residual field in the one fact of each type I sampled. Card 3.3 reports placements "with too large a residual" and the architecture calls a placement "a value with its residual" (`docs/ARCHITECTURE.md`, "A placement is a value with its evidence"). Today the residual could only travel in the note. That is worth settling in 3.3, since a definition change needs Matt's say (`SKILL.md:145`).
- **A session's packs, events and findings** are `activity.flight` (by `session_id`), `activity.flight-event` (by `flight_id`) and `record.finding` (`about` is an array holding session and flight ids). The explorer filters all of these in Python after one read per type (`fpv:explorer/server.py:59-73`). I did not check whether the query language can address array elements through `attr/3` (`docs/QUERY.md:144-156` speaks only of scalar leaves and containers), so a Datalog select of findings by session is unverified. Filter in Go.
- **How big a read is.** Summing payload bytes in the local facts files, the largest type is `activity.flight.betaflight` at about 72 KiB, `activity.flight.edgetx` about 68 KiB, `record.finding` about 49 KiB, and all types together about 319 KiB over six session days. These are upper bounds, since a resent fact counts twice. Against the 512 KiB default bound, one unwindowed read per type is fine today. At roughly 12 KiB per session for the blackbox type, it would cross after something like 40 more sessions. That is a rough extrapolation, and it is why the 413 window split in the earlier text is insurance now and a need later.

### A decision to confirm, not one I should make

`docs/ARCHITECTURE.md:130` records Matt's "reuse anam if possible" with a preference for an export and "a small /v1 reader only if anam cannot export one". Anam can export one, but not as it stands and not cheaply (a new leaf package, a tag scheme it does not have, a change on anam's board and gate). This research recommends B because the rung 1.4 condition, a leaf package with tagged versions, is not met today. That departs from the letter of Matt's preference, so the DA should tell him so plainly and let him choose between B now with the anam card filed for later, and A first. The draft card above serves either.

### Not verified

- I did not call the daemon and did not read any token or `.env`, so the live behaviour of the fpv reader token (plain or recording) and the fpv daemon's `max_read_bytes` are not confirmed.
- I did not build a leaf package or a generated client, so every size for A and B outside the two probe binaries is an estimate from line counts.
- I did not read `definitions/activity.flight-event.json`, so question 3 stays as the earlier text left it.
