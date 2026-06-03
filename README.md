# SSH Docker Library

`ssh-docker-library` is a new standalone Go component that extracts the simple SSH-to-Docker execution path from
`ssh-gateway` without changing the existing `ssh-gateway` service.

This first version is intentionally small:

1. listen for SSH on `:2222` by default,
2. interpret the SSH username as the Docker container name,
3. authorize through a pluggable interface,
4. default to allow-all authorization,
5. run `docker exec` into the target container,
6. open a simple interactive shell inside the container.

## Current SSH contract

Use this format:

```text
ssh -p 2222 <containerName>@localhost
```

Example:

```bash
ssh -p 2222 my-container@localhost
```

## Current behavior

- Client authentication is bypassed by default for local development.
- The username becomes the target Docker container name.
- `shell` sessions are supported.
- `exec` requests are not implemented yet.
- PTY resize and advanced forwarding are not implemented yet.
- Authorization is bypassed by default.
- If `SSH_HOST_PRIVATE_KEY_FILE` is not set, the server generates an ephemeral in-memory host key on startup.

## Environment variables

Optional environment variables:

- `BIND_ADDRESS` default: `:2222`
- `DOCKER_BINARY` default: `docker`
- `CONTAINER_SHELL` default: `/bin/sh`
- `SSH_DOCKER_LIBRARY_LOG_COMMANDS` default: `false`
- `SSH_HOST_PRIVATE_KEY_FILE` optional; if unset, an ephemeral host key is generated automatically

## Run locally

Run these exact commands from the repository root:

```bash
go run ./components/ssh-docker-library/cmd/server
```

## Run locally with a persistent host key

If you want a stable SSH host fingerprint between restarts, run these exact commands from the repository root:

```bash
mkdir -p .tmp/ssh-docker-bridge
ssh-keygen -t ed25519 -f .tmp/ssh-docker-bridge/host_ed25519 -N ''
export SSH_HOST_PRIVATE_KEY_FILE=$PWD/.tmp/ssh-docker-bridge/host_ed25519
go run ./components/ssh-docker-library/cmd/server
```

## Connect to a local container

Replace `my-container` with your running Docker container name:

```bash
ssh -p 2222 my-container@localhost
```

If you want verbose client-side SSH logs, run:

```bash
ssh -vvv -p 2222 my-container@localhost
```

## Verify the component

Run these exact commands from the repository root:

```bash
go test ./...
go run ./cmd/server
```
