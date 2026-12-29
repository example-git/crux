---
name: provider-plugins
description: Use to create, adapt, validate or repair Crux provider plugin manifests, provider presets and image provider bundles, including adding a secondary model service from API documentation without Provider Studio.
user-invocable: true
---

# Author a Crux provider bundle

Produce a usable source directory with `manifest.json` at its root. Do the authoring directly; no Studio session or Crux source checkout is required. For an existing bundle, inspect its files before editing. Keep unrelated providers, installed snapshots, accounts and default models untouched.

## 1. Establish the API contract

Identify the service, endpoint, requested models and authentication method from the request, existing material and the provider's official API docs. Check the exact wire protocol, streaming format, tool support, model IDs, limits, and any required headers. A marketing name or an OpenAI-compatible label alone does not distinguish Chat Completions from Responses. Ask only for missing decisions that affect the result. Never request a live secret to write a manifest.

Use the target Crux binary's `crux schema <target>` for field names, types, enums, required properties and `$defs`. Inspect `crux plugins list --json` for ownership conflicts when available. Do not assume a development checkout matches the installed release.

## 2. Pick the smallest contract that implements the service

- **Provider preset** (`crux schema provider-preset-plugin`): use when a compiled provider type already implements the API and only a catalog, endpoint, environment key and supported headers are needed. This is usually the right choice for a secondary OpenAI-compatible Chat Completions service. No custom operations, OAuth, instruction files or compatibility adapters.
- **Full provider** (`crux schema provider-plugin`): use when the service needs explicit operations, auth flows, request/response mappings, streaming events or other supported capabilities. Verify that the host implements the required protocol and transport. A schema-valid generic JSON operation alone does not implement an arbitrary API.
- **Image provider** (`crux schema image-provider-plugin`): separate contract for image generation/editing. Use its credential, HTTPS origin, model, limit, option and workflow definitions, not a text inference operation.

If the API requires unsupported host behavior, identify the exact gap. Don't invent manifest fields, borrow a private adapter, or add executable code to a bundle.

## 3. Read the embedded guide and matching example

Use `view` on these **virtual paths**, not a shell or a web URL. Read the relevant sections of `crux://skills/provider-plugins/references/README.md` with `offset` and `limit`. The guide covers bundle types, installation and branding near the start; identity and compatibility; models, configuration, credentials and endpoints; transforms and operations; streaming, retries, usage and validation. Search by heading within the returned text. Relative links to repository files outside the references below are not virtual paths; use `crux schema` for schemas.

- Preset: `crux://skills/provider-plugins/references/examples/deepseek-preset.plugin/manifest.json`
- Minimal full provider: `crux://skills/provider-plugins/references/examples/minimal.plugin/manifest.json`
- Full Responses/SSE and OAuth: `crux://skills/provider-plugins/references/examples/responses-oauth.plugin/manifest.json` (page through with `offset` and `limit`). Its declared text is at `crux://skills/provider-plugins/references/examples/responses-oauth.plugin/instructions/native.txt`.
- Optional branding: `crux://skills/provider-plugins/references/examples/deepseek-preset.plugin/branding.json` and `crux schema provider-branding`.

Examples illustrate structure, not permission to reuse identities or assume API capabilities. Replace example IDs, publisher, names, origins, paths, credentials, models and defaults. Drop repository-relative top-level `$schema` links when not applicable. Keep the embedded configuration schema's own dialect declaration.

## 4. Write the bundle

Create `<id>.plugin/manifest.json` in the requested output location or the workspace, outside managed plugin storage. Use UTF-8, one JSON object, no comments or duplicate keys, at most 1 MiB. Keep docs, scripts, credentials and validation artifacts outside the bundle.

- Declare `manifest_version: 1`, the correct `plugin_type`, a stable plugin ID, SemVer, honest publisher metadata and supported `compatibility.host_api` range. Use a distinct logical provider ID for an independent service. Don't claim protected IDs or impersonate an official publisher. For updates preserve identity and account namespace; bump the release version for a changed bundle.
- **Preset:** put `type`, `api_endpoint`, `api_key` (e.g. `"$EXAMPLE_API_KEY"`), `models`, `default_large_model_id` and `default_small_model_id` under `preset`. Use the service's API base, not the full completion route. Match the preset model shape, including prices per million tokens. Don't copy example prices or report unknown prices as free.
- **Full provider:** use `provider.account_namespace`, `provider.default_large_model`, `provider.default_small_model` and top-level `models`. Declare input/output modalities. Include `configuration.schema` as a closed Draft 2020-12 object with explicit `properties` and `additionalProperties: false`.
- **Both text contracts:** defaults must reference declared, unique model IDs. One model can fill both slots. Use documented positive context and output limits; output cannot exceed context. Declare reasoning levels, defaults, caching and attachments only when supported. Bundle defaults do not change the user's current selection.
- **Full operations:** declare exactly one `inference` operation. Map its method and absolute path to a named endpoint with narrowly allowed schemes and hosts. Check the final URL for missing or duplicated version prefixes. Bind credentials only to intended endpoint audiences. For checked API-key support verify the documented `model-catalog` operation and host feature; never guess `/models`. For OAuth use the service's supported grant, client registration, scopes, endpoints and redirect or device flow.
- Trace every reference from operation to endpoint, auth, headers, transforms, tool codec, stream and errors. Verify tool call/result IDs round-trip and terminal events finish the turn. Remove unused example capabilities and dangling references. Include only declared, safe instruction files and optional valid branding. Keep all secrets in host-managed inputs or supported environment references.

## 5. Validate and hand off

Parse all authored JSON. When available, validate against the matching Draft 2020-12 schema emitted by Crux, then review the guide's semantic checks separately. Confirm no example hosts, secrets, unintended model IDs, missing files or unbound references remain. Distinguish JSON parsing, schema validation, host acceptance and live inference in the report.

Creating a bundle does **not** authorize installation, trust, login, network probes, or changing the default provider. Give the exact source path, provider/model IDs, credential variable names or sign-in method, and next command using the actual path:

```sh
crux plugins install ./example.plugin
```

For inspection only, `--no-trust` still installs a snapshot. Use `--update` only for an intended replacement; it can change matching global and workspace references. After authorized installation, check `crux plugins list --json`, restart Crux and verify the model is available. Only run a supported live check with authorization; `crux plugins test <provider-id> --check connection` is not a model inference test. Use `crux-config` for account setup and explicit model selection.
