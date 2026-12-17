# Video quality definition snapshot

`media.video-quality.json` is version 1 from the ThinkPad catalog at
`/home/matt/Projects/anam_fpv`, commit
`c963b689c17d22e2d7fdbbded202c152fbf4259d`, read on 2026-12-17.
The live HTTP endpoint returned 401. No token or other secret was read.
This is a catalog snapshot, not an authenticated live-definition response.

The existing propose definition fixtures cover the other types. Video quality
had no fixture before rung 6.4. The new fixture also stands unchanged in
`definitions/history/media.video-quality.v1.json`.

The v1 method params permit scalar values, including the full quality Params.
The closed top-level object rejects `no_picture_s`. Tests use the v2 draft in
`definitions/media.video-quality.json` and prove that v1 rejects the full payload.
Matt must rehearse the draft on the scratch record and publish it before real
submission. The draft changes only the version, guidance and one optional field.
