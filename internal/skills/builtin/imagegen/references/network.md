# Authentication and permission behavior

Read this file if the native `imagegen` tool fails or asks for approval.

## Why approval appears

The native tool makes an outbound request to an image endpoint and writes one or more workspace files. Crux asks for one typed image-operation approval after validating and canonicalizing the request. Edit inputs outside the workspace also require external-read approval.

This is not a Bash-command approval. Do not relaunch Crux or route generation through Bash to avoid or reproduce it.

## Backend and credential resolution

When `backend` is omitted or set to `auto`, the native image client tries credentials in this order:

1. The active account from the configured Codex provider, including refresh through the shared provider account path. Requests go to the ChatGPT-backend Codex image endpoint.
2. The configured OpenAI API provider account. Requests use that account's resolved API key and endpoint.

## Missing credentials

For `auto`, tell the user to sign in with Codex through Crux or configure an OpenAI API account, then retry. Never ask the user to paste an API key in chat.

## Safety

The tool bounds request inputs and responses, validates output paths before queueing, refuses existing outputs unless replacement was explicitly approved, and supports cancellation through the shared task service. Treat any proposed broader network or filesystem access as a separate operation requiring its own justification and approval.
