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
