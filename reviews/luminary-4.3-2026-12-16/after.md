# After

- 2026-12-16 [sol] Hickey review found the read set already present in the detector's arm reports, including unplaced logs. The carry rule now uses that value instead of absence from a pack. Two regressions cover a pack move and a held placement. Missing evidence still carries, with an incomplete total.
- 2026-12-16 [sol] Armstrong review checked that proposal output is still read only and no server write path was introduced. The Python batch failure work remains blocked by the sandbox. No claim is made about submitter behaviour that has not been built or tested.
- 2026-12-16 [sol] Helland and Kleppmann review found that snapshot W describes a read, not an entry's write time. Both proposal files now record their own read W and previous hashes for every line. The Anam request describes an atomic identity guard, a session guard for newly added facts, retry behaviour, partial batches and the current changes API's limits.

## Verification

The initial pack move regression failed because the old flight listed both logs and carried the moved log's recording. The approval regression failed separately for outcome alone and note alone. The no-log held event regression failed with status left. Each passed after its corresponding change.

Commands use a temporary Go build cache because the sandbox refuses the default cache directory. No live Anam write was attempted.

```text
GOCACHE="$TMPDIR/rung-43-gocache" go test ./internal/propose -count=1
ok  github.com/mattjoyce/fpv-workbench/internal/propose  1.613s

GOCACHE="$TMPDIR/rung-43-gocache" go test -race ./internal/propose -count=1
ok  github.com/mattjoyce/fpv-workbench/internal/propose  5.060s

GOCACHE="$TMPDIR/rung-43-gocache" go vet ./internal/propose
exit 0, no output

GOCACHE="$TMPDIR/rung-43-gocache" GOLANGCI_LINT_CACHE="$TMPDIR/rung-43-lint-cache" golangci-lint run --config "$HOME/Projects/go-quality/.golangci.yml" ./internal/propose
0 issues.

GOCACHE="$TMPDIR/rung-43-gocache" FPV_WORKBENCH_CONFIG="$HOME/Projects/fpv-workbench/config.yaml" go test ./internal/propose -count=1
ok  github.com/mattjoyce/fpv-workbench/internal/propose  12.636s
```

The explicit live records test skipped with `connect: operation not permitted`. The configured package result above must not be read as live verification. No timing test failed, so no flaky timing failure was declared.

```text
mkdir -p "$HOME/fpv-submitter-wip/scripts"
excerpt from mkdir, Operation not permitted

rsync -a --exclude=.git --exclude=cache/ ./ "$HOME/tmp-gate-4.3/"
exit 11, mkpath refused with Operation not permitted
```

The gate command chained after rsync did not execute. Python tests did not run because the required submitter copy could not be created. The card remains doing with four Done-when boxes open.
