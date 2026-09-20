# Artifacts and images

Workers can create Matrix-deliverable artifacts with three tools:

- `capture_screenshot`: browser viewport, full page, or a visible CSS-selected element.
- `render_mermaid`: Mermaid to PNG/SVG via Kroki's HTTPS API.
- `download_image`: download an image only after the worker supplies a source page and explicit identity evidence.

Artifacts are written to `NEOPOKE_WORKSPACE/.artifacts/task-<id>` with mode 0600 and a sidecar manifest. The daemon, not the worker, reads that allowlisted task directory through non-symlink file descriptors, validates the SHA-256 digest, real file signature, MIME, size (20 MiB maximum), path containment, and SVG safety, then uploads those exact validated bytes through Matrix's media API as `m.image` or `m.file`. For retrieved images, provenance, attribution, and verification evidence remain in the internal manifest while Matrix receives the pictures alone by default; visible provenance and a task report are included only when Hanz explicitly requests them. The task directory is removed after delivery, including on upload errors. Workers cannot use these tools to upload arbitrary filesystem paths.

## Authentic image policy

For photos of real subjects, use official agencies, manufacturers, museums, or adequately sourced Wikimedia Commons. Image downloads, every redirect, and source hosts must resolve publicly; local/private destinations are rejected. The source-page caption/metadata must identify the exact requested subject or variant; filenames and visual resemblance alone are insufficient. Include attribution/license when available. Reject AI-generated images, ambiguous search thumbnails, mislabeled subjects, and close lookalikes. Report uncertainty instead of sending a guess.

For example, an F/A-18E/F request must be sourced as Super Hornet (and preferably identify E or F), not merely “Hornet”; exclude legacy F/A-18A/B/C/D, EA-18G, F-16, and generated imagery unless requested.

## Operational notes

The browser sidecar serializes captures with its existing browser lock. Full-page captures are capped at 10,000 × 30,000 CSS pixels. Mermaid source is sent to `https://kroki.io`; do not use it for confidential diagrams. Upload failures are reported in the manager's completion notice and local temp files are still cleaned up.
