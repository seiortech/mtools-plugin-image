# Image Utility Plugin (`com.mtools.image`)

External Live UI plugin for `mtools` providing pure-Go and ONNX-accelerated image workflows:

- **Compress & Convert**: `WebP`, `AVIF`, `JPG`, `PNG`, `GIF`, `BMP`, `TIFF`, `ICO`, and `SVG` minify, with quality slider, target max-size search (`500 KB`–`5 MB`), auto-downscale, presets (`Web`, `Privacy`, `Social`, `Email`, `Archive`), and optional Edit & Erase composition.
- **Resize & Crop**: Interactive visual crop box, aspect ratio presets, batch apply, rotate/flip, and `Fit` / `Exact` / `Scale %` resizing.
- **Strip EXIF**: Lossless metadata removal (JPEG APPn/COM incl. progressive scans & post-EOI trailers, PNG chunks, WebP chunks, SVG metadata) with optional ICC preservation, auto-orient, and atomic in-place overwrite.
- **Remove BG**: Pure-Go (`Corner Flood`, `Paper Luminance`, `Color Key` with hex/swatches/eyedropper) and AI Subject (`U2-Net` ONNX) with feathering, edge decontamination, edge shift, solid/gradient/blurred-image backdrops, and an in-app AI Models Manager.
- **Edit & Erase**: Non-destructive editor with Object Eraser (`Telea`, `PatchMatch`, `LaMa`/`MI-GAN` ONNX), Brush/Highlighter/Alpha Eraser, Flood Fill, Text & Numbered Callouts, Pixelate/Blur Redaction, Shapes, Clone Stamp, Adjustments, Watermark, and scrollable Edit History with per-layer visibility toggles.

See [`docs/plugins/image.md`](../../docs/plugins/image.md) and [`docs/plugins/image-audit.md`](../../docs/plugins/image-audit.md) for architecture and audit details.
