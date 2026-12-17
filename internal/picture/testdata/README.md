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
