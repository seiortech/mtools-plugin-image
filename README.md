# mtools-plugin-image

Image Utility external plugin (`com.mtools.image`) for [mtools](https://github.com/seiortech/mtools).

## Features
- **Batch Compression & Format Converter**: WebP, AVIF, PNG, JPG, and SVG (rasterize & minify).
- **Image Resizer & Visual Crop Tool**: Batch resize by dimensions, scale, or max file size target (e.g. `<= 2 MB`), plus interactive aspect-locked crop.
- **EXIF Privacy Stripper**: Inspect and losslessly strip EXIF, GPS, and XMP metadata with automatic orientation baking.
- **Dual-Engine Background Remover**: Built-in pure-Go solid/chroma/paper removal + on-demand U²-Net AI subject segmentation via `pure-onnx`.
