#!/usr/bin/env bash
# Light clean of one goggle DVR clip: spatial-first denoise plus a little sharpening.
# Usage: scripts/clean_clip.sh IN.mov OUT.mp4 [START_S DURATION_S]
# Chosen on 2026-12-12 (kanban 10) from tests on VID00002 100-104 s: hqdn3d at mild temporal strength
# keeps detail in fast motion; temporal medians and atadenoise ghost, nlmeans goes waxy and is 8x slower.
# It does not repair breakup (lost colour plus snow): those frames need replacing, not filtering.
set -euo pipefail
in=$1; out=$2; ss=${3:-}; t=${4:-}
args=(); [[ -n $ss ]] && args+=(-ss "$ss"); [[ -n $t ]] && args+=(-t "$t")
ffmpeg -v error -y "${args[@]}" -i "$in" -vf "hqdn3d=3:2:4:3,unsharp=5:5:0.5" -c:v libx264 -crf 16 -preset slow -c:a aac -b:a 96k "$out"
