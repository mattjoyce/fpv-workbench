---
rung: 6
status: doing
claimed_by: claude
blocked_by: [5.1-serve]
tags: [video, link, analysis]
---

# Quality indices for every second of every flight

Carries fpv card 11 (design and Matt's notes there): video, breakup, reception, RX, TX, plus context; RF signatures scenery cannot make; baselines per clip; radio numbers as context, not ground truth; a fit across sessions flags what departs. Split into rungs when reached.

## Narrative
- 2026-12-12 [claude] Drafted with ARCHITECTURE.md, after Matt set the shape: stages 2 to 4 a Go binary invoked by Claude in fpv (or any AI) given the sources and Anam; stage 5 the explorer in his browser.
- 2026-12-14 [claude] Parallel work, per Matt: a video cleaner and colour grader is being built in fpv, under `work/2026-12-12/clean-proto/` (git-ignored, not ours). It measures per-frame saturation, detail and mono dropout, which overlaps this rung's video index. Read it before designing here, and do not edit or run it.
- 2026-12-17 [claude] Split per Fable's design (`.claude/design-6.md`): 6.1 link and context lanes, 6.2 picture measures, 6.3 breakup index and baselines, 6.4 summaries to Anam, 6.6 fit across sessions. 6.1 claimed.
