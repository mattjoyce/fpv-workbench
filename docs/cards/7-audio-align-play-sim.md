---
rung: 7
status: todo
claimed_by: null
blocked_by: [5.1-serve]
tags: [audio, align, explorer]
---

# Audio: align by motor tone, play in step, simulate the motors

Carries fpv card 16. Split into rungs when reached:

- **Align.** The Zoom WAV to the blackbox by the motor tone predicted from eRPM against its spectrogram (sturdier than burst matching); check the Zoom's own clock, set on 12-11.
- **Play.** A stereo or binaural mix from the A-format, made once and cached, in step with the video; switch between Zoom and goggle sound (the goggle track is empty: no microphone on the C03 camera or the VTX).
- **Sim.** Motor sound from the blackbox eRPM, four voices, labelled as a simulation.

## Narrative
- 2026-12-12 [claude] Drafted with ARCHITECTURE.md, after Matt set the shape: stages 2 to 4 a Go binary invoked by Claude in fpv (or any AI) given the sources and Anam; stage 5 the explorer in his browser.
- 2026-12-14 [claude] Parallel work, per Matt: a sound engine is being built in the trainer, `/Volumes/Projects/FPVTrainer-flytest`. The Sim part of this rung may reuse it rather than write motor voices again. Read it before designing here, and do not edit it.
- 2026-12-14 [claude] Matt's call: the sound engine being built in `/Volumes/Projects/FPVTrainer-flytest` comes into the workbench and drives the Sim part, fed by the blackbox eRPM, rather than new motor voices written here. Until this rung starts it belongs to the agent building it, and its files are not edited from here.
- 2026-12-20 [opus] Split on reaching it, Matt choosing sound next. 7.1 is the align (`7.1-sound-align`). Play and sim stay here until reached.
- 2026-12-22 [sonnet] Matt asked for the Sim part next, "fold in the sound engine, and sync with motor data", so 7.3 (`7.3-motor-sound-sim`) was taken before 7.2 (Play). Play stays here, to become 7.2 when reached.
- 2026-12-26 [sonnet] Play carded as 7.2 (`7.2-zoom-sound-play`) on reaching it.
