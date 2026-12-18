# Cleaner provenance

Ported from the `clean-proto` module in fpv's ignored
`work/2026-12-12/clean-proto/` after the ownership handoff recorded in fpv
commit `0753110` on 2026-12-18. Original source files were `main.go`,
`adaptive.go`, `osd.go`, `grade.go`, `video_io.go` and `cleaner_test.go`.
The nine prototype tests remain, with the grade test in `internal/grade`.

The port keeps the numerical cleaning policy, cell thresholds, grade recipes,
and OSD rules. `internal/picture` supplies saturation, HF and mono status for
both the streaming pre-stage and pass-0 samples. `CellExc` remains a masked,
per-cell quantity used by the cleaner's temporal blend and OSD restoration.

The workbench adds configured tool paths, output confinement, the shared heavy
slot, supervised process groups, and bounded ordered stages. It retains atomic
output on success. The output contains the processed video stream, without
audio, as in the prototype.

Preview, serve, studio, their web assets and health-track recording belong to
6.5b. Source media, built binaries and generated bundles were not copied.
