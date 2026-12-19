# Code Quality Review: Extract, Media, Clean, and Grade

**Date:** 2026-12-19  
**Scope:** `internal/extract/`, `internal/blackbox/`, `internal/radiolog/`, `internal/traces/`, `internal/video/`, `internal/dsp/`, `internal/clean/`, `internal/grade/`

## Scope & Strengths

**Files read:**
- `internal/grade/`: `grade.go` (and `grade_test.go`)
- `internal/clean/`: `run.go`, `pipeline.go`, `stages.go`, `ordered.go`, `adaptive.go`, `kernels.go`, `osd.go`, `output.go`, `video_io.go`, `gyro_specs.go` (and `cleaner_test.go`)
- `internal/extract/`: `extract.go`, `run.go`, `traces.go`, `picture.go`
- `internal/video/`: `container.go`, `motion.go`, `picture.go`, `series.go`, `stream.go`, `version.go`
- `internal/blackbox/`: `decode.go`, `label.go`, `modes.go`, `parse.go` (and `parse_test.go`)
- `internal/radiolog/`: `radiolog.go`, `flightmode.go`
- `internal/traces/`: `traces.go`
- `internal/dsp/`: `fft.go`
- Cross-checked `internal/jobs/queue.go` (for `job.Release` ownership guarantees) and `internal/picture/picture.go` (for `Measure` preconditions).

**What is solid:**
- **Staged-file lifecycle & refcounting (`internal/extract/extract.go`, `run.go`):** Unlinking the staged copy immediately in `unnamedFile`, refcounting via `staged.retain()` / `staged.Close()`, and handing release to `jobs.Queue`'s `ownership` wrapper (plus the abandonment-cleanup goroutine in `bounded`) properly prevents premature close or file leaks even when jobs are cached, refused, cancelled, or abandoned.
- **Output safety (`internal/clean/output.go`):** `safeOutput` / `outsideData` / `resolvePath` thoroughly guard the data root against symlink traversal, dangling symlinks, case-insensitive filesystem aliasing (`os.SameFile`), and input==output overwrites, with atomic temp-file replacement.
- **Pipeline backpressure & concurrency (`internal/clean/stages.go`, `ordered.go`):** Bounded `preSem`/`jobSem` semaphores, per-worker private `scratch` buffers, single-owner `frameWriter` for temporal EMA and OSD cache, and `sync.Pool` recycling are race-free and deadlock-free.
- **Numerical hygiene & cross-arch determinism (`internal/dsp/fft.go`, `internal/video/motion.go`, `internal/radiolog/radiolog.go`):** Explicit FMA-avoiding `dsp.Mul`, zero-spectrum guard (`mx == 0`) in phase correlation, strict `NewEstimator` dimension checks, and `radiolog.integer` range checking are clean and well-reasoned.
- **Cache keys (`internal/extract/extract.go`, `traces.go`):** `cacheKey` / `TraceKey` unify key construction across writers and readers, including job versions, mode-table revisions, and binary-digest-qualified tool versions.

---

## Findings

### 1. Custom JSON grades omitting `"saturation"` silently desaturate output to grayscale
- **File and line:** `internal/grade/grade.go:128-163`, `internal/grade/grade.go:309-318`, `internal/grade/grade.go:395-398`
- **Severity:** `important`
- **What's wrong:** `Lookup` unmarshals inline JSON (`{...}`) and `@file.json` custom grade specs into a zero-valued `var g Spec`, so an omitted `"saturation"` field stays `0.0` despite `Spec.Saturation` documenting `default 1.0`. `Validate` accepts `0`, and `Compile` only restores `lut.SatScale = 1.0` when `g.ID == "none"` and all other tone fields are zero (`grade.go:316-318`). Any custom grade that adjusts luma/warmth/sharpen without explicitly specifying `"saturation": 1.0` compiles with `SatScale = 0`, which zeroes `(cb - 128)` and `(cr - 128)` in `ApplyScene`. (Initializing `g := Spec{Saturation: 1.0}` before `json.Unmarshal` fixes the default while preserving explicit `"saturation": 0`.)
- **Concrete case where it breaks:** Passing `-grade '{"gamma":1.2}'` or `-grade '{"points":[{"x":0,"y":0},{"x":0.5,"y":0.6},{"x":1,"y":1}]}'` (or an equivalent `@grade.json`). `Lookup` sets `g.ID = "custom"` and `g.Saturation = 0`; `Compile` returns `LUT{Enabled: true, SatScale: 0}`; `ApplyScene` writes `128` to every `Cb` and `Cr` byte, silently turning the cleaned clip monochrome.

### 2. Encoder pipe failures drop `ffmpeg` stderr because `ctx.Err()` preempts `written.err` / `encErr`
- **File and line:** `internal/clean/pipeline.go:177-197` (triggered by `internal/clean/ordered.go:123-137`)
- **Severity:** `important`
- **What's wrong:** When `frameWriter.writeOrdered` fails to write or flush to the encoder pipe, it calls `cancel()` before returning `result.err`. In `pipelineError`, the `if ctx.Err() != nil` check (`pipeline.go:181-183`) runs before `if written.err != nil` (`187-189`) and `if encErr != nil` (`190-192`), returning `errors.Join(ctx.Err(), written.err, decErr, encErr)` without `enc.stderr.String()`. As a result, `encode pipe` stderr formatting on lines 187–189 is unreachable for write/flush errors, and the actual `ffmpeg` encoder failure reason is discarded.
- **Concrete case where it breaks:** Running `clean` with `-encoder nvenc` on a host without an NVIDIA GPU/CUDA library, or filling the output disk mid-encode. `ffmpeg` writes the cause to `enc.stderr` and exits; `writeOrdered` hits `EPIPE`, calls `cancel()`, and `pipelineError` takes the `ctx.Err() != nil` branch, returning `context canceled / write |1: broken pipe / exit status 1` with no `ffmpeg` stderr.

### 3. Pass-0 OSD sampling fails on valid short clips (< 4 frames) and seeks past `-t` bounds
- **File and line:** `internal/clean/osd.go:56-83`, `internal/clean/osd.go:146-152`
- **Severity:** `important`
- **What's wrong:** When `span <= 0.5` seconds, `osdSampleTimes` forces `numSamples = max(6, ...)` (`osd.go:62`) and generates 6 timestamps spaced by `1/m.FPS` (`osd.go:77-79`), regardless of how many frames actually exist in the clip or requested `-t` range. `osdQuorum` then requires `minQuorum = min(4, len(samples)) = 4` decoded frames (`osd.go:146-147`). Valid clips with 1–3 frames therefore fail Pass-0 OSD map building, and short `-t` slices sample timestamps beyond `endS`.
- **Concrete case where it breaks:** Running `clean.Run` with default `OSDRestore: true` on a valid 3-frame 30 fps clip (`Duration = 0.1s`). `osdSampleTimes` schedules 6 grabs at `0s, 0.033s, 0.067s, 0.100s, 0.133s, 0.167s`; the last 3 seek past EOF and return short-frame errors; `osdQuorum` fails with `build OSD map: OSD map quorum not met (3/6 frames decoded)`.

### 4. `loadGyroSpan` uses strict CSV defaults that reject real `blackbox_decode` edge cases
- **File and line:** `internal/clean/kernels.go:138-159`
- **Severity:** `important`
- **What's wrong:** `loadGyroSpan` constructs a default `csv.NewReader` (`FieldsPerRecord = 0`, `TrimLeadingSpace = false`, `LazyQuotes = false`) and aborts on the first `csv.Reader` error or short row. In contrast, `internal/blackbox/parse.go:167-170, 258-261` explicitly sets `FieldsPerRecord = -1`, `TrimLeadingSpace = true`, `LazyQuotes = true`, and skips truncated rows because `blackbox_decode` CSVs put spaces after commas and frequently end with a cut-off final line when power is lost mid-frame.
- **Concrete case where it breaks:** Passing a `blackbox_decode` CSV whose final row is truncated (fewer columns than the header) or has a leading space before a quoted field to `clean.Run` via `-bbl path:offset`. `r.Read()` returns `csv.ErrFieldCount` (or `bare " in non-quoted-field`) and aborts the entire clean run instead of using the valid gyro samples before the cut-off line.

### 5. `blackbox.number` overflows `int64` without range check on `I64` float cells
- **File and line:** `internal/blackbox/parse.go:323-342`
- **Severity:** `pre-existing`
- **What's wrong:** When `strconv.ParseInt` fails on a `traces.I64` cell (i.e. `time (us)`), `number()` falls back to `strconv.ParseFloat`, computes `int64(math.Round(f * math.Pow10(decimals)))` without checking that the scaled value fits in `[math.MinInt64, math.MaxInt64]`, and `inRange(v, traces.I64)` unconditionally returns `true`. Out-of-range finite floats (or floats that overflow to `±Inf` after scaling) silently convert to architecture-dependent saturated `int64` values (`math.MinInt64` on amd64, `math.MaxInt64` on arm64) instead of being rejected.
- **Concrete case where it breaks:** A corrupted `time (us)` cell such as `"1e20"` or `"1e308"` in a decoded blackbox CSV. `ParseFloat` succeeds as finite, `int64(math.Round(f))` overflows, `inRange` returns `true`, and `readRows` keeps the row with a bogus timestamp instead of incrementing `p.noClock` and skipping it (also breaking arm64/amd64 parity).

### 6. `traces.Read` misreports gzip checksum/truncation errors as trailing bytes
- **File and line:** `internal/traces/traces.go:218-220`
- **Severity:** `nit`
- **What's wrong:** At the end of `traces.Read`, `if _, err := br.ReadByte(); !errors.Is(err, io.EOF)` returns a hardcoded `"trailing bytes after the last column"` error for both `err == nil` (actual trailing bytes) and any non-EOF error (such as `gzip.ErrChecksum` or `io.ErrUnexpectedEOF` when verifying the gzip trailer).
- **Concrete case where it breaks:** Reading a trace file whose gzip CRC32/ISIZE trailer is corrupted or truncated. `br.ReadByte()` returns `gzip.ErrChecksum` or `io.ErrUnexpectedEOF`, which is swallowed and reported to the caller as `"trailing bytes after the last column"`.
