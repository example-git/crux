# Image API context

These parameters describe the endpoints behind Crux's native `imagegen` tool. Call the tool rather than invoking an endpoint, SDK, script, or hidden CLI directly.

## Authentication paths

- With `backend: auto`, a usable configured Codex account uses the ChatGPT-backend Codex image endpoints and defaults to `gpt-image-2`.
- Otherwise, `backend: auto` uses the configured OpenAI API account and defaults to `gpt-image-1`.
- Codex edit inputs are sent as bounded inline data URLs. OpenAI API edit inputs use bounded multipart uploads.

## Parameters

- `backend`: `auto` or an installed image-provider plugin ID; omitted means `auto`
- `prompt`: text prompt
- `model`: optional image model override
- `n`: output count from 1 through 10
- `size`: `auto` or `WIDTHxHEIGHT`
- `quality`: `low`, `medium`, `high`, or `auto`
- `background`: `transparent`, `opaque`, or `auto`

`generate` is text-only. Pass every edit target or style, composition, mood, or subject reference through edit mode's ordered `images` list, then identify each image's role by index in the prompt. The native tool does not expose a mask parameter.

## Popular `gpt-image-2` sizes

- `1024x1024`
- `1536x1024`
- `1024x1536`
- `2048x2048`
- `2048x1152`
- `3840x2160`
- `2160x3840`
- `auto`

For explicit `gpt-image-2` dimensions, the maximum edge is 3840 pixels, both edges must be divisible by 16, the long-to-short ratio must not exceed 3:1, and total pixels must be from 655,360 through 8,294,400.

## Transparent backgrounds

Try `background: transparent` first. If the endpoint rejects transparency or the result is unsuitable, a local chroma-key fallback is available:

1. Generate the subject on a flat distinctive key color, named explicitly in the prompt.
2. Read `crux://skills/imagegen/scripts/remove_chroma_key.py` and copy it verbatim to `tmp/imagegen/remove_chroma_key.py`.
3. Run `python3 tmp/imagegen/remove_chroma_key.py --input <input> --out <output>` on the generated file to convert the key color to alpha. Do not modify the helper. Replace an existing output only with explicit consent.

If the subject cannot be extracted cleanly, explain the tradeoff before accepting an imperfect result.

## Output and limits

- The native client decodes bounded base64 responses and writes exactly the requested output count.
- Input images are limited to 16, 50 MiB each, and 200 MiB total.
- Each decoded or downloaded output is limited to 100 MiB; the complete API response is limited to 512 MiB.
- Output paths are validated before queueing and reserved against other active image jobs.
- Non-forced output writes use exclusive creation, so an external file created after queueing still cannot be silently overwritten.
- Large sizes, high quality, and multiple variants increase latency and cost.
- If an optional value is unsupported by the selected model, omit it only when doing so preserves the user's requested outcome.
