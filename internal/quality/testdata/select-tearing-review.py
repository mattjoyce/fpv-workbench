"""Draw the 6.3c review without opening media. Inputs are replay JSON only.

Usage: python3 select-tearing-review.py MAIN HEAD FLAGS PREVIOUS_REVIEW OUTPUT
MAIN and HEAD are TestReplayCache arrays (or quality CLI documents). FLAGS is
TestReplayCache -oracle-flags output. PREVIOUS_REVIEW is the committed 6.3b
review, whose 20 sample seconds are excluded from both pools.
"""

import hashlib
import json
import random
import re
import sys
from pathlib import Path


def clips(path):
    data = json.loads(Path(path).read_text())
    return {Path(c["id"]).name: c for c in (data["clips"] if isinstance(data, dict) else data)}


def select(main_path, head_path, flags_path, previous_path, output_path):
    main, head = clips(main_path), clips(head_path)
    flags = json.loads(Path(flags_path).read_text())
    previous = set()
    for category, clip, second in re.findall(
        r"\| (newly flagged|unflagged) \| (VID\d+\.mov) \| (\d+) \|",
        Path(previous_path).read_text(),
    ):
        previous.add((clip, int(second)))
    if len(previous) != 20:
        raise ValueError("expected the twenty prior 6.3b review seconds")
    first_shift = {}
    for flag in flags:
        if flag["RowShift"]:
            key = (Path(flag["File"]).name, flag["Frame"] // 60)
            first_shift[key] = min(first_shift.get(key, flag["Frame"]), flag["Frame"])
    newly, unflagged = [], []
    for clip, result in sorted(head.items()):
        for second, value in enumerate(result["seconds"]):
            key = (clip, second)
            if key in previous or value["frames"] != 60:
                continue
            if value["state"] == "breakup" and main[clip]["seconds"][second]["state"] == "clean" and key in first_shift:
                newly.append(key)
            if (value["state"] == "clean" and value["breakup"] == 0 and
                value["picture_frames"] == value["matched_frames"] ==
                value["regional_measured_frames"] == value["row_shift_measured_frames"] == 60):
                unflagged.append(key)
    rng = random.Random(20261219)
    new_draw = rng.sample(sorted(newly), 10)
    clean_draw = rng.sample(sorted(unflagged), 10)
    rows = [(c, s, first_shift[(c, s)], "newly flagged") for c, s in new_draw]
    rows += [(c, s, s * 60 + rng.randrange(60), "unflagged") for c, s in clean_draw]
    lines = [
        "# Light tearing blind review, 17 December", "",
        "Drawn on 2026-12-18 without opening media. Reviewer pending. The builder has not viewed these frames. The coordinator must shuffle the rows and keep categories apart from the blind reviewer. No eye labels or claims of accuracy have been added.", "",
        f"Seed 20261219 with Python random.Random.sample without replacement. Sorted clip/second pools contain {len(newly)} newly flagged and {len(unflagged)} unflagged full seconds. The prior 6.3b twenty-second sample is excluded. Draw ten newly flagged then ten unflagged seconds, followed by randrange(60) for each unflagged frame. The recorder clock is 60/1 fps and frame numbers are zero based.", "",
        "Newly flagged means clean on origin/main, breakup on HEAD and at least one row_shift flag. Inspect the earliest such flag. Unflagged means clean with zero union flags, sixty picture frames and complete match, chroma-burst and row-shift coverage. Categories are sampling strata, never ground truth.", "",
        "| Clip | Second | Frame to inspect | Category | Time in seconds |",
        "|---|---|---|---|---|",
    ]
    lines += [f"| {c} | {s} | {f} | {category} | {f / 60:.6f} |" for c, s, f, category in rows]
    lines += ["", "Run from the repository root with measured JSON outputs, without a media decoder.", "", "```sh", "python3 internal/quality/testdata/select-tearing-review.py MAIN HEAD FLAGS internal/quality/testdata/regional-review-2026-12-17.md OUTPUT", "```", "", "Input SHA-256 values", ""]
    for label, path in [("main", main_path), ("head", head_path), ("flags", flags_path), ("prior review", previous_path)]:
        lines.append(f"- {label} `{hashlib.sha256(Path(path).read_bytes()).hexdigest()}`")
    Path(output_path).write_text("\n".join(lines) + "\n")


if __name__ == "__main__":
    select(*sys.argv[1:])
