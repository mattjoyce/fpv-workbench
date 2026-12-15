# Before review for rung 5.1


### Hickey (values and places, simple and easy)

1. **The snapshot is one value at one W.** Python keeps a cache per type, each read at its own moment, and reports the largest W (`legacy/explorer/server.py:33-51`), so a bundle can mix watermarks. **Decision.** One read of every type through `anam.Reader.Facets` (`internal/anam/reader.go:254-275`), which pins W on the first answer and refuses a moved one (`internal/anam/timeline.go:80-92`).
2. **A bundle is a new value.** Python writes `url`, `start`, `has_csv`, `t` and `end` into the cached payloads (`server.py:85-97`). **Decision.** The snapshot keeps each payload as raw JSON. The bundle builder decodes into a fresh map, adds fields and encodes. A test builds two bundles and checks the snapshot's bytes did not change.
3. **Telemetry complects evidence with placement.** Python caches thinned telemetry with absolute times under the fact id (`server.py:119-121, 149, 174-175`), so a superseded `at` never reaches it. This is live today, as the six stale 12-12 files show. **Decision.** The thinned series is a pure function of the cached traces, in bin numbers. The handler adds `start` from the snapshot on each request. Nothing placed is ever cached.
4. **Identity is content.** Python finds a CSV by parsing the fact's path (`server.py:105-115`). The blackbox, radio and recording facts all carry a sha256 (live, all of them). **Decision.** Cache keys come from the fact's digest and the fact's type through `extract.KeyFor` (`internal/extract/extract.go:194-199`). Serve never sniffs a path to decide a kind.
5. **Easy is not simple on the video path.** Calling `Queue.Do` for every request looks right because it "returns a cached result". But its hit path hashes the whole output (`internal/jobs/store.go:544-560, 300-326`), which is about 400 MB per range request. **Decision.** Two paths. Reads use `Store.Lookup` and `Store.OpenOutput` (`store.go:259-279, 368-381`), which take no slot and hash nothing. Only a miss calls `Queue.Do`.
6. **The page is a value too.** "Unchanged" is a claim until something checks it. **Decision.** A test pins the sha256 of the three embedded files.
7. **The page reads a clip's clock at rate 1.** It maps time as `rec.start + video.currentTime` (`app.js:119-139`). All eleven clip placements on Anam carry `rate_ppm` 1000 and the 12-12 clips run 280 to 325 s, so late in a clip the picture and the charts are up to 325 ms apart. This is inferred from the definition and the code, not measured in a browser. Python has the same error. **Decision.** Keep it in 5.1, write it down as a version 1 limit, and fix it in the first rung after parity (question Q4).
8. **The policy is data.** Python's 20 s is a constant in code (`server.py:39`). **Decision.** One config key, `anam_refresh`.
9. **One shared datum.** What handlers need together is the snapshot, Anam's state and the tool versions. **Decision.** One immutable `View`, swapped whole.

### Armstrong (failure, supervision, what restarts what)

1. **The tree.** systemd user unit, then the `serve` process, then three parts (the HTTP server, the refresher goroutine, and the `jobs.Queue` supervisor with its worker and the ffmpeg process group). **Decision.** Serve holds nothing that cannot be rebuilt, so a crash of the process is the unit's to restart, and nothing inside recovers a panic.
2. **Anam down is a state.** **Decision.** A failed refresh keeps the last view and records since when and what kind (`anam.ErrNotAnswering`, `ErrTokenMissing`, `ErrTokenRefused`, `ErrUnexpected`, `internal/anam/errors.go:10-25`). Serve starts with Anam down and never exits for it.
3. **A poison record must not become a crash loop.** **Decision.** The snapshot builder is total. A payload it cannot use is an error that keeps the old view. Tests feed it junk.
4. **A hung NAS reaches no context.** Python reads `site_markers.json` from the share inside the bundle request (`server.py:82-84`). **Decision.** Every data root read in a handler runs under `config.Within` (`internal/config/check.go:39-55`). A silent share gives `markers` null and one log line.
5. **A busy slot answers at once.** `tryLock` is non-blocking (`internal/jobs/tool_unix.go:19-25`), and card 2.2's narrative says so. The page cannot retry a video. **Decision.** The video handler retries `Queue.Do` every 2 s while the request lives, up to `job_timeout`, then answers 503.
6. **A caller that leaves does not cancel accepted work.** That is already true (`internal/jobs/queue.go:144-178`). A request still waiting for the worker when its browser leaves is dropped, which is right.
7. **Worker down.** After the restart budget, `Queue.Down()` is true for good (`queue.go:180-198`). **Decision.** Serve keeps answering cached reads, says so in `/api/status`, and is restarted by hand. It does not exit by itself.
8. **A failed remux is a result.** A clip ffmpeg refuses stays failed until the key changes (`store.go:552`). Serve has no retry flag. **Decision.** Accept for 5.1 and say so in the README.
9. **Shutdown.** The signal context exists (`cmd/workbench/main.go:28`). **Decision.** `Shutdown` with a 5 s deadline, then `Queue.Close` (which kills the tool's group), then `Store.Close`.

### Fielding x Nygard (the third pair)

I chose this pair because the seam is a frozen HTTP contract with one known client, served by a new process that sits between four things that fail (Anam, the share, ffmpeg, a CDN). Fielding asks what the contract is. Nygard asks what each integration point does to the others.

1. **The contract is what the one client reads.** **Decision.** `docs/api-v1.md` lists Python's routes and shapes, and marks which fields the page reads.
2. **Version 1 has no version in its paths.** The page calls `/api/sessions` and friends (`app.js:91, 108, 186, 188`), while ARCHITECTURE's contract row says `/api/v<n>`. **Decision.** The bare paths are version 1 for good. `/api/v1/...` is an alias to the same handlers, so the row is true.
3. **No request names a W.** The page takes a bundle at one W and asks for telemetry later, when the server may hold another. **Decision.** A stated limit of version 1.
4. **Failure codes.** Python turns every exception into 500 (`server.py:280-284`). **Decision.** Keep Python's codes, since the rung forbids API changes. Better codes are version 2.
5. **Ranges follow the RFC.** Python never answers 416 and breaks on some headers (`server.py:293-306`). **Decision.** `http.ServeContent`. Python's bugs are not carried.
6. **Validators.** **Decision.** `ETag` is the manifest's `output_sha256`, quoted, with no `Last-Modified`. This adds a header and changes nothing the page sees.
7. **Bulkhead.** **Decision.** The read path and the heavy path share no lock. A test holds the slot from outside and proves a cached range still answers.
8. **Timeouts.** **Decision.** `ReadHeaderTimeout` 10 s and `IdleTimeout` 120 s. No write timeout, since a first open can wait minutes and a clip streams for as long as it plays.
9. **Steady state.** Each clip adds 360 to 414 MB to a local cache, and `cache prune` goes by entry age, not last use (`internal/jobs/prune.go:88-124`). **Decision.** Document it. `doctor`'s `cache_space` check already warns.
10. **Out of our hands and unchanged.** The page loads uPlot and Leaflet from a CDN (`index.html:7-8, 86-87`) and map tiles from OpenStreetMap (`app.js:540`). It also puts Anam text into `innerHTML` (`app.js:403-406, 555-557`). Both are today's behaviour and belong to a page rung.
