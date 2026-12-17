# Working rules

Follow docs/LADDER.md. Use one card per rung and claim it before starting.
Append narrative entries as `- YYYY-MM-DD [agent] ...`. Preserve earlier entries.
A card's "Done when" is never rewritten. It is only ticked, or changed by Matt.
Commit often. Each rung ends with working code and a commit.
Use the Hickey and Armstrong questions before design and review the code after.
Add one more luminary pair when the rung's seam calls for it.
A rung is done when `~/Projects/go-quality/check.sh .` exits 0.
Work on a branch and open a pull request. CI must pass before merge, for admins too.

Return errors to the caller and log them once at the boundary.
Choose a mutex or channels for each shared datum. Prefer real components over
mocks. Define interfaces where they are used. Call `t.Parallel()` unless a
test changes process state.

Process one media file at a time. Never rsync onto NAS project folders.
Other agents work in parallel: a video cleaner and colour grader in fpv's
`work/` and a sound engine in `FPVTrainer-flytest`. Leave their files alone, and
do not run heavy ffmpeg work on fpv's clips while theirs may be running.
Both come into the workbench later (rungs 6.5 and 7).
fpv's `BOUNDARIES.md` (Matt, 2026-12-17) decides who edits what, and wins
where this repo disagrees. fpv collects data and posts every fact to Anam. The
workbench analyses, holds only the reader token, and never posts. It writes into
fpv only `anam/out/<date>/workbench-*.jsonl` (by `workbench propose`),
`anam/facts/<date>-workbench.jsonl` (its findings) and
`flights/<session>/*-report.json`. Hand fpv a request through Matt for anything
else. fpv picks up proposals from `workbench status <session>`.
Push to GitHub and pull from the other clones. Run `date` before writing a
time. Refer to secrets only by name.
