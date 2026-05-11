# kongctl-ext-sync-oas-servers

`kongctl` extension that fetches a Konnect control plane, reads its `proxy_urls`, rewrites the top-level `servers` block for an API version's OpenAPI 3 spec, and uploads the updated spec back to Konnect.

## Command

```sh
kongctl sync-oas-servers --control-plane-name <cp-name> --api-name <api-name> [--version-name <version-name>] [--dry-run] [--force-server <url>]
```

Flags:

- `--control-plane-name` required control plane name to read `config.proxy_urls` from unless `--force-server` is used
- `--api-name` required API name whose version should be rewritten
- `--version-name` optional API version name; if omitted, the extension requires the API to have exactly one version
- `--force-server` optional manual server URL override; repeat the flag to set multiple servers and skip control plane lookup
- `--dry-run` rewrite without uploading the updated spec

## Behavior

The extension:

1. Loads the parent `kongctl` runtime context.
2. Reuses the parent profile and auth with `runtimeCtx.KonnectSDK(...)`.
3. Resolves the API by name.
4. Either resolves the control plane by name and converts `proxy_urls` into OpenAPI server URLs, or uses `--force-server` values directly.
5. Fetches the target API version spec.
6. Replaces only the top-level OpenAPI `servers` array.
7. Uploads the rewritten spec back to Konnect unless `--dry-run` is set.

Only OpenAPI 3.x specs are supported. AsyncAPI and OpenAPI 2.x versions are rejected.

## Local Development

Build the runtime before linking. `kongctl` does not compile extension source during install or link.

```sh
go test ./...
go build -o bin/kongctl-ext-sync-oas-servers .
kongctl link extension .
kongctl get extension mheap/sync-oas-servers
kongctl sync-oas-servers --control-plane-name <cp-name> --api-name <api-name> --dry-run
kongctl sync-oas-servers --control-plane-name <cp-name> --api-name <api-name> --version-name 1.0.0
```

When you are done testing:

```sh
kongctl uninstall extension mheap/sync-oas-servers
```

## Local Install Workflow

```sh
kongctl install extension .
kongctl list extensions
kongctl uninstall extension mheap/sync-oas-servers
```

## Release Artifact Layout

Release archives should extract to:

```text
kongctl-extension.yaml
README.md
bin/kongctl-ext-sync-oas-servers
```

Use `.tar.gz` assets for Go binaries so executable bits are preserved.
