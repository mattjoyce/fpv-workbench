# Video quality definition snapshot

`media.video-quality.json` is version 1 from the ThinkPad catalog at
`/home/matt/Projects/anam_fpv`, commit
`c963b689c17d22e2d7fdbbded202c152fbf4259d`, read on 2026-12-17.
The live HTTP endpoint returned 401. No token or other secret was read.
This is a catalog snapshot, not an authenticated live-definition response.

The existing propose definition fixtures cover the other types. Video quality
had no fixture before rung 6.4.

The v1 method params permit scalar values, including the full quality Params.
Payloads use v1 unchanged. Analysed frames exclude no-picture frames, the breakup
fraction uses that denominator, and the note gives no-picture duration. Tests
validate complete payloads against this snapshot, including all-no-picture clips
whose optional bins field is absent. No definition migration is needed.
