---
name: cloudinary-upload
description: Upload local files or images to the project's Cloudinary CDN (cloud "cyeam") via `cyeam upload`. Converts images to webp on storage and uploads into a target folder. Use when the user wants to upload images/files to Cloudinary, batch-upload a directory, or asks "上传图片到cloudinary", "传图", "upload to cloudinary".
---

# Cloudinary Upload (`cyeam upload`)

Uses the built-in `cyeam upload` command (pure Go, no `cld` CLI, Python, or shell scripts required).
Images are converted to **webp** on storage and uploaded into a flat target folder.

## Commands

```bash
# Upload one or more files (default folder: uploads, images converted to webp)
cyeam upload file1.png file2.jpg

# Specify target folder
cyeam upload -f blog-images file1.png

# Upload a directory: top-level regular files, flat (no recursion, hidden files skipped)
cyeam upload -f blog-images ./my-images

# Keep original format (skip webp conversion)
cyeam upload -r file.png

# Custom public_id (single file only; default is filename without extension)
cyeam upload --public-id hero-banner banner.png

# Print bare URLs (one per line) instead of the default JSON envelope
cyeam upload --pretty -f blog-images a.png
```

Default JSON output embeds `data` as an array of `{file, public_id, secure_url, format, bytes, width, height, folder}`.
Use `secure_url` for Markdown/HTML embedding.

## Credentials

Resolution order:
1. `CLOUDINARY_URL` environment variable (`cloudinary://<api_key>:<api_secret>@cyeam`).
2. Credentials saved by `cyeam upload login` (system keychain, falling back to `~/.cyeam/cloudinary.json` with `0600` permissions).

Save credentials once (never hardcode or commit them):

```bash
# Pipe from stdin so the secret does not enter shell history
printf '%s\n' "$CLOUDINARY_URL" | cyeam upload login

# Or pass explicitly
cyeam upload login --url 'cloudinary://<api_key>:<api_secret>@cyeam'

# Delete saved credentials
cyeam upload logout
```

If credentials are missing, run `cyeam upload login` and ask the user for the API key/secret
(Cloudinary console → Settings → Access Keys, or Vercel `cyeam_admin` env vars
`CLOUDINARY_API_KEY` / `CLOUDINARY_API_SECRET`; cloud name is `cyeam`).

## Behavior

| Behavior | Default |
|----------|---------|
| webp conversion | `format=webp` for image extensions (`jpg/jpeg/png/gif/bmp/tiff/tif/webp/heic/heif/avif`), skipped with `-r` |
| target folder | `-f` flag (default `uploads`); `public_id` becomes `<folder>/<name>` |
| overwrite | Same `public_id` overwrites the existing asset |
| public_id | Filename without extension, or `--public-id` for a single file |
| non-image files | Uploaded unchanged via `/auto/upload` |

## Common mistakes

- **Searching for `scripts/upload.sh` or `cld`** → obsolete; use `cyeam upload` directly.
- **Expecting subdirectories to upload recursively** → directory arguments are flat by design; pass subdirectories explicitly if needed.
- **Passing `--public-id` with multiple inputs** → only supported for a single file.
