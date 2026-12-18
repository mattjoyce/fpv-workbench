# Picture vectors

`vectors.json` is a portable contract. Each vector defines a width and height,
rectangular byte tiles for Y, Cb and Cr, an optional previous luma tile, and raw
expected measures. Repeat each tile horizontally and vertically, truncating at
the plane's dimensions. Chroma width and height are (dimension + 1) / 2 with
integer division. No image scaling occurs. An absent previous tile means frame
zero and a null diff_prev.

The file's comment derives the expected values by hand from the read-only
clean-proto and Python source. Run `go test ./internal/picture` from the repo
root. A cleaner port can read the same tiles, call measureFrameStats and compare
sat, hf and mono directly. They use float32 arithmetic. Other measures use
float64 arithmetic. Trace encoding rounds code values to six decimals.

The canonical chroma stride vector deliberately puts chroma on unsampled
columns. The Go test also places impulses at and beyond the canonical row-band
bounds and checks a fractional saturation against float32(7)/3.


`hf_exc` is not the cleaner's `CellExc`. `CellExc` (`adaptive.go:101-131`) is per grid cell, skips OSD pixels and their four neighbours, and treats cells with four or fewer valid pixels as zero, and the cleaner compares each cell to fixed lo and hi thresholds. `hf_exc` here is one mean over the whole unmasked interior, so snow in a few cells is diluted and OSD strokes add an offset. The cleaner's thresholds do not apply to it, and 6.5 cannot swap `CellExc` for it. 6.3 decides whether snow needs a per-region statistic, which would bump `picture.Version`.

The workbench decodes with bit-exact flags and clean-proto uses default sws flags (`video_io.go:184`). The functions agree bit for bit on the same planes, but on a clip that is not yuv420p the chroma conversion rounds differently, so `sat` on real clips may differ slightly from the cleaner's.

Picture version 3 adds independent maximum luma row jitter and chroma HF in
16-luma-row windows inside [48,330), starting at 48, 56 and so on. Both ends
clamp to the frame. The final full window anchors at the lower boundary, so
only bands shorter than 16 rows produce a shorter window. Chroma uses integer
half rows at native resolution. Empty stencils give zero. The old whole-frame
statistics retain their existing bands and arithmetic.

`ChromaBurst` is a separate pure function over the current frame and previous
Y, Cb and Cr planes. For each native chroma row inside that band, it takes the
median of positive chroma change in excess of co-located luma change. Chroma
averages absolute Cb and Cr change, while luma averages absolute change over
the corresponding 2x2 block.
The burst selects the largest row median inside the maximum-chroma-HF
window, subtracts the median across all measured rows and clamps at zero.
Equal-HF ties choose the larger local burst. Histograms
keep the two central values exact, including even widths. This rejects minority
text, preserves opposite-sign colour changes and subtracts ordinary global
colour motion. Nil previous planes give a nil first measurement. All previous Y, Cb and Cr
planes must be supplied together. The extraction
process owns and copies previous planes; the picture package retains no state.
The trace encodes the first chroma_burst as Missing, separately from zero.

The tiled vectors retain their old measures. Horizontal chroma stripes give
the same four or six codes in each window and vertical luma stripes give
80 codes of jitter. `regional_test.go` derives a narrow luma impulse as
160/15 minus 80/14, or 104/21. The final-window impulse at row 328 gives
160/15 minus 40/14, or 164/21, in the anchored [314,330) window.

A full-width Cb change of 16 with unchanged Cr gives a row change of eight.
Exactly half a row averages middle values zero and eight to four. A minority
leaves the row median at zero. Opposite-sign Cb changes have the same magnitude
and retain eight. Changing every row equally subtracts itself to zero. The
vectors assert that neither current nor previous planes are modified and that
bad previous-plane lengths fail. The first nil and an empty band remain distinct.

Picture version 5 adds `RowShift`, a pure borrowed-plane measurement with
hand-derived vectors in `tearing_test.go`. Eight-pixel-wide stripes alternate
between zero and 80. A four-pixel displacement changes half the sampled pixels,
so zero-shift mean absolute difference is 40 and exact alignment costs zero,
giving gain 40. An eight-pixel displacement changes every sample, giving 80.
Previous gains and the across-row median are zero for an isolated new tear.
The same displaced frame as its own predecessor subtracts its whole gain.
A four-pixel shear on every row has gain 40 everywhere and subtracts its own
median. A uniform brightness pulse cannot be reduced by more than half through
alignment and gives zero. The right-window vector proves segment coverage.
Nil previous remains distinct from measured zero. `RowShift` reports alignment
gain in code values rather than a displacement estimate in pixels.

Temporal corroboration requires the two rows' best shifts into the previous
frame to differ by exactly their spatial shift. The larger temporal residual
must be less than half their spatial disagreement and caps the gain. A new
stripe row whose previous row is flat 40 cannot be corroborated, since every
temporal shift costs 40 against its 40-code spatial disagreement.
