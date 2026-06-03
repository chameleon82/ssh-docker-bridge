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
- `exec` requests are supported.
- Local `direct-tcpip` channels are supported for SSH local port forwarding.
- Remote forwarding and advanced SSH forwarding modes are not implemented yet.
- Authorization is bypassed by default.
- If `SSH_HOST_PRIVATE_KEY_FILE` is not set, the server creates and reuses a development host key under your system
  temporary directory.
- The server also writes a matching public key file so you can add it to `~/.ssh/known_hosts` once and avoid the host
  authenticity prompt on later connections.

## Environment variables

Optional environment variables:

- `BIND_ADDRESS` default: `:2222`
- `DOCKER_BINARY` default: `docker`
- `CONTAINER_SHELL` default: `/bin/sh`
- `SSH_DOCKER_LIBRARY_LOG_COMMANDS` default: `false`
- `SSH_HOST_PRIVATE_KEY_FILE` optional; defaults to a reusable development key path in your temp directory
- `SSH_HOST_PUBLIC_KEY_FILE` optional; defaults to `<private-key-path>.pub`
- `SSH_PRINT_HOST_PUBLIC_KEY_HINT` default: `true`; prints the exact command to append the host key to
  `~/.ssh/known_hosts`

## Run locally

Run these exact commands from the repository root:

```bash
go run ./cmd/server
```

## Trust the local SSH host key once

Start the server once, then copy the printed `add_host_command` value from the server logs and run it in your terminal.

Or run these exact commands manually:

```bash
mkdir -p ~/.ssh
touch ~/.ssh/known_hosts
ssh-keygen -R '[localhost]:2222'
cat "${TMPDIR:-/tmp}/ssh-docker-bridge-host_ed25519.pub" >> ~/.ssh/known_hosts
```

After that, connect without the authenticity prompt:

```bash
ssh -p 2222 my-container@localhost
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
