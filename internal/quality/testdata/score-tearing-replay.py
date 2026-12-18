"""Score a TestReplayCache head replay against the 12-12 labels. Usage: score.py LABELS MAIN HEAD"""
import json, sys
from pathlib import Path
labels = json.load(open(sys.argv[1]))
def clips(p):
    d = json.load(open(p))
    return {Path(c["id"]).name: c["seconds"] for c in (d["clips"] if isinstance(d, dict) else d)}
main, head = clips(sys.argv[2]), clips(sys.argv[3])
lab = {}
def add(f, s, l):
    c = l.get("correction")
    r = l.get("flagged_frame_review")
    lab[(f, s)] = dict(label=c["label"] if c else l["label"], disputed=bool(r and r.get("status") == "disputed"), corrected=bool(c), expected=(c or l).get("expected_state"))
for l in labels["labels"]: add(l["file"], l["second"], l)
for l in labels["eye_checked_by_claude"]["labels"]:
    for n in range(l["from"], l["to"] + 1): add(l["file"], n, l)
st = lambda m, f, s: m[f][s]["state"]
clean = [(k, v) for k, v in sorted(lab.items()) if v["label"] == "clean" and not v["disputed"]]
disp = [(k, v) for k, v in sorted(lab.items()) if v["disputed"]]
print("labelled seconds", len(lab), "asserted clean", len(clean), "disputed", len(disp))
bad = [k for k, v in clean if st(head, *k) != "clean"]
print("asserted clean now not clean:", bad)
print("asserted clean was not clean on main:", [k for k, v in clean if st(main, *k) != "clean"])
for k, v in disp: print("disputed", k, "main", st(main, *k), "head", st(head, *k))
borderline = [k for k, v in sorted(lab.items()) if v["label"] == "borderline"]
for k in borderline: print("borderline", k, "main", st(main, *k), "head", st(head, *k))
misses = [("VID00002.mov",77),("VID00004.mov",178),("VID00006.mov",140),("VID00006.mov",287),("VID00002.mov",244)]
for k in misses: print("asserted miss", k, "main", st(main, *k), "head", st(head, *k))
# damaged-labelled recall
dam = [(k, v) for k, v in sorted(lab.items()) if v["label"] != "clean" and v["label"] != "borderline" and not v["disputed"]]
print("damaged-labelled", len(dam), "head breakup/no-picture", sum(st(head, *k) != "clean" for k, v in dam), "main", sum(st(main, *k) != "clean" for k, v in dam))
print("damaged-labelled now clean:", [k for k, v in dam if st(head, *k) == "clean"])
tot = {}
for f in sorted(head):
    n = [i for i, s in enumerate(head[f]) if s["state"] == "breakup" and main[f][i]["state"] == "clean"]
    r = [i for i, s in enumerate(head[f]) if s["state"] != "breakup" and main[f][i]["state"] == "breakup"]
    print(f, "breakup main", sum(s["state"] == "breakup" for s in main[f]), "head", sum(s["state"] == "breakup" for s in head[f]), "newly breakup", len(n), "lost", len(r))
