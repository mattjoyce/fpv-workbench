# Local branch refs lost from the NAS copy, 2026-12-26

- **Status:** branches restored the same day (see Recovery at the end). T3 checkpoint refs unaccounted for.
- **Repo:** `/mnt/Projects/fpv-workbench` (the NAS copy). GitHub is not affected.
- **Caused by:** Claude, in the fpv session on the ThinkPad.
- **Written:** 2026-12-26 15:25 AEDT by the same session. State below is as read between 15:03 and 15:24.

## Summary

While deleting a temporary branch, git failed to replace `.git/packed-refs` and the file was gone afterwards. Claude retried the delete without investigating the error, and git wrote a new `packed-refs` with a header and no refs. 39 local branches lost their refs. The last commit of each is still in the object store and in that branch's reflog.

## Impact

| What | State |
|---|---|
| 25 local branches also on GitHub | ref missing; last local commit equals GitHub's |
| 14 local-only branches | ref missing; last commit known only from the local reflog |
| Older GitHub tracking refs | were missing; another client's fetch at 15:04:56 wrote them again |
| `refs/remotes/origin/placement-facet`, `rung-2.4`, `rung-3.1` | reflog but no ref. None is on GitHub now, so they may have been stale already |
| T3 checkpoint refs (`refs/t3/`) | unknown. One loose ref survives. Any that were packed left no list, and a search for unreachable commits timed out |
| Tags | GitHub has none. Local-only tags, if any were packed, can't be ruled out |
| `main`, `cards-1219` and 9 other loose branches | intact |
| Working tree, index, GitHub | not changed by this |

Worktrees whose branch is in the table below show commit `0000000` in `git worktree list`.

## Timeline (AEDT)

| Time | Event |
|---|---|
| 15:01:17 | Claude starts a command that fetches `cards-1219`, adds a temporary worktree in `/tmp` on branch `cards-1219-fpv1226`, commits two card files and pushes them to `origin/cards-1219` (`3fa6bbe`, PR #48). The push succeeds |
| before 15:02:25 | The same command runs `git worktree remove`, then `git branch -D cards-1219-fpv1226 -q`. It fails: `error replacing .git/packed-refs: Permission denied` |
| 15:02:33 | Next command starts. Its `ls` finds no `.git/packed-refs*`, and `git worktree list` shows `0000000` for many branches. The same command goes on to retry the delete without stopping on either sign |
| 15:02:46 | The retry succeeds. `packed-refs` is written, 46 bytes, header only |
| about 15:03 | Claude checks for lock files, the push and the working tree, and concludes the cleanup was clean. It missed the lost refs |
| 15:03 to 15:06 | Claude notices the 46-byte file and confirms the loss with read-only checks |
| 15:04:56 | Another client fetches with `--no-tags --no-auto-gc` and rewrites the tracking refs. Not run by the fpv session |
| after 15:06 | Claude reports to Matt and offers a repair. Matt asks for this write-up and no corrective action |
| 15:23:48 | Another fetch updates `origin/main` and adds `origin/rung-3.1b-throttle-curve`. T3 checkpoint files are being written in `.git` at 15:24, so a T3 session is active |

## Cause

**Established.** `packed-refs` was absent after the first failed delete and header-only after the second. Deleting a branch makes git rewrite that file.

**Likely, not proven.** The NAS is mounted over SMB (`cifs`, `nounix`). Git replaces the file by renaming a new one over it. The server probably removed the old file and then refused the rename, perhaps because another client had it open. A leftover `.git/refs/heads/.smbdeleteAAA1538e4.4` from 12-18 shows deletes of open files on this share have gone wrong before. No copy of the old `packed-refs` was seen, so its exact contents are unknown.

**Claude's errors.**
- Retried a failed write to git's metadata without reading the error or looking at the file.
- Put the check and the retry in one command, so the warning signs could not stop the retry.
- Used a local branch and worktree in the shared repo for a docs change. A separate clone in `/tmp` would not have touched it.
- Checked only its own branch, the lock files and the working tree afterwards.

## Correction to what Matt was told

Claude first told Matt that 37 branches were lost, 23 of them on GitHub. The right figures are 39 and 25. The 14 local-only branches were counted correctly.

## Risks while this is open

- `git gc` or `git prune` could delete commits that no ref or reflog reaches, such as packed T3 checkpoints. The listed branches are held by their reflogs until those expire.
- `git worktree prune` would remove worktree records that show which branch each one had.
- Creating a branch with a lost name starts a new history under the old name.

## Recovery options, none carried out

1. Restore `packed-refs` from a NAS snapshot or backup taken before 15:02 on 2026-12-26, if one exists. This is the only known way to recover the full list of T3 refs. Refs that have moved since are loose files, which take precedence.
2. Recreate the branches from the table below, after copying `.git/refs`, `.git/logs` and `.git/packed-refs` aside. This does not recover T3 checkpoints.
3. Leave it. The 25 branches on GitHub can be checked out from there. The 14 local-only ones would depend on their reflogs.

## Prevention, proposed

- Treat any error on `packed-refs`, refs or the index as a stop: look before retrying.
- fpv sessions make card changes in a fresh clone under `/tmp` and never create or delete branches in the NAS copy.
- After any ref change on the share, compare `git for-each-ref` before and after.

## Lost branch refs

The commit is the last entry in each branch's reflog. Each was checked to exist as a commit object.

| Branch | Last commit | On GitHub |
|---|---|---|
| `placement-facet` | `f51fae6118ee1e62bffe372ab741ef3c51b4a915` | no |
| `t3/bring-video-cleaner-in` | `4e53e2f2cca7d29d05fa0631667aaca3098e36ef` | no |
| `t3/detect-light-tearing` | `4e53e2f2cca7d29d05fa0631667aaca3098e36ef` | no |
| `t3/late-disarm-crash` | `2ae5075a27abac47343b1c1f055e45edf7cbe790` | no |
| `t3/regional-breakup-index` | `fdb7f68b34e4184335f9d422e943096465f141a5` | no |
| `t3/regional-breakup-review` | `d7c019dc991498ee9b4ffad4a6819a9be89cfcdf` | no |
| `t3/status-proposal-freshness` | `2ae5075a27abac47343b1c1f055e45edf7cbe790` | no |
| `t3/status-proposal-reporting` | `2ae5075a27abac47343b1c1f055e45edf7cbe790` | no |
| `t3/test-proposal-freshness-joins` | `3d6876a2a964b0253af93dff553d4a96cb8978a9` | no |
| `worktree-agent-a2084bfc29c96cac1` | `8d207174a5ed951b580c1fd686b2eb984ec0668b` | no |
| `worktree-agent-a5155fe66c69a904a` | `dfad659a761e2c31acec85895dcb436b2d7c4948` | no |
| `worktree-agent-a60d837122813f601` | `0074c520fa60716e8182986cbd7b7b8e03003324` | no |
| `worktree-agent-aca4acdae7c1ba429` | `8d207174a5ed951b580c1fd686b2eb984ec0668b` | no |
| `worktree-agent-ae39e87202bda3767` | `980018a720c66de88a159d6088f9742c78cee1d2` | no |
| `card-3.4-submit` | `0074c520fa60716e8182986cbd7b7b8e03003324` | yes, same commit |
| `card-4.3-box1` | `b7e92ca4c80a74b1ca88ee0ff911ff502dbdc155` | yes, same commit |
| `cards-1218` | `45ae2baa0026a6b682333058d47edf36eb27c47d` | yes, same commit |
| `close-3.4` | `6fcf707a9df8cfee9a9022e2df2146e2b6829bff` | yes, same commit |
| `close-4.1` | `dfad659a761e2c31acec85895dcb436b2d7c4948` | yes, same commit |
| `docs-boundaries` | `5a163c215a96aa6ecc362553cee840c715649609` | yes, same commit |
| `fix-interrupt-flake` | `a2e527c293f39a20d54b33c07bc7f1f70817ceac` | yes, same commit |
| `listen-port-check` | `75007e802805c19ea0643aae143d0b5f2b416285` | yes, same commit |
| `live-test-after-submit` | `4e89e409d9c1bbce107a11fc2a05ac3cf2c423fe` | yes, same commit |
| `rung-2.4b-status-proposals` | `1fcf2164706dc8e13c20bc8465deeec1a55e88bf` | yes, same commit |
| `rung-2.4b-tests` | `36815a4c3b73c2ac92648ccb83369e8f7574e69f` | yes, same commit |
| `rung-3.4-v2` | `b929850835bb985725a272a95ab4cd72687de338` | yes, same commit |
| `rung-4.1` | `bf4d6d3c6cf314f6ee56348ae28581aff212dcef` | yes, same commit |
| `rung-4.1b-late-disarm-crash` | `2843342d49b3e22476dc6a7d762a2cc12021df27` | yes, same commit |
| `rung-4.2` | `16965e5df84f5c06ad4a4934e8d2f1a6de2b926b` | yes, same commit |
| `rung-4.3` | `3ca89e974a4a35d0c0067dafccdda1d69f6f07d0` | yes, same commit |
| `rung-5.1` | `aae88a41c93a67746d918589488507aca93fd2b8` | yes, same commit |
| `rung-5.2` | `37501e4202b790a1a83af245481500dc29bc18f3` | yes, same commit |
| `rung-6.1` | `a9c617d6d39a348e912c204fec6e51c23450e793` | yes, same commit |
| `rung-6.2` | `331b1a1d845b2136c3a73645633b8122309f6eea` | yes, same commit |
| `rung-6.3` | `d352d3b0a580d29d97ce4515391f9041ebb3a0cd` | yes, same commit |
| `rung-6.3b` | `68dd1028f17427abc0a604d1c887ee8ea81394f0` | yes, same commit |
| `rung-6.3b-regional-breakup` | `5637e1f4050bc4c6fcc93710e03d1f2606cdaca1` | yes, same commit |
| `rung-6.4` | `634944f6b759678d03e977729a1b3ddc6d2f3aa3` | yes, same commit |
| `submit-12-12` | `980018a720c66de88a159d6088f9742c78cee1d2` | yes, same commit |

## Recovery, 2026-12-26 15:36 AEDT

Done by Claude in the workbench session on the Mac, at Matt's ask. This is option 2 above.

- All 39 branches in the table are back, as individual ref files under `.git/refs/heads/`. `packed-refs` was not touched.
- Before writing, the table was checked against the reflogs (39, identical) and every commit against the object store.
- After writing, there are 50 local branches and no worktree shows `0000000`.
- The earlier `.git/refs`, `.git/logs` and `packed-refs` are copied to `~/wb-gitrepair-2026-12-26` on the Mac.
- Not recovered: any T3 checkpoint refs that were packed. No NAS snapshot was found among the shares visible from the ThinkPad; snapshots on the NAS itself were not checked.
- Not restored: `origin/placement-facet`, `origin/rung-2.4` and `origin/rung-3.1`, which are no longer on GitHub.
- Avoid `git gc` and `git prune` here until you are content that no T3 checkpoint is wanted.
