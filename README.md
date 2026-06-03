# ssh-docker-bridge

SSH bridge into Docker containers with PTY shell support, exec request support, and SSH local port forwarding into the container.

## Which binary should I use?

Use the binary that matches the operating system and CPU architecture of the machine where you will run the bridge.

### Check your machine architecture

Run these exact commands on the target machine:

```bash
uname -a
uname -m
arch
```

### Architecture mapping

- `x86_64` or `amd64` -> use `linux/amd64`
- `aarch64` or `arm64` -> use `linux/arm64`

Examples:
- If `uname -m` prints `x86_64`, use `ssh-docker-bridge-linux-amd64`
- If `uname -m` prints `aarch64`, use `ssh-docker-bridge-linux-arm64`

### Verify a built binary before running it

Run this exact command:

```bash
file <binary-name>
```

Expected output examples:
- amd64 binary: `ELF 64-bit LSB executable, x86-64`
- arm64 binary: `ELF 64-bit LSB executable, ARM aarch64`

If you run the wrong binary for the machine architecture, you will see an error like:

```bash
cannot execute binary file: Exec format error
```

## Build relay helper binaries

The bridge embeds Linux relay helper binaries used for `direct-tcpip` port forwarding. Build the helper for the Linux architecture you need before building the main server.

### Build linux/amd64 relay helper in Docker

```bash
docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o internal/dockerexec/relay_linux_amd64 ./cmd/relayhelper'
```

### Build linux/arm64 relay helper in Docker

```bash
docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o internal/dockerexec/relay_linux_arm64 ./cmd/relayhelper'
```

## Build main server

### Build main server locally for your current machine

```bash
go build -o ssh-docker-bridge ./cmd/server
```

### Build main server for linux/amd64 in Docker

```bash
mkdir -p dist

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o dist/ssh-docker-bridge-linux-amd64 ./cmd/server'
```

### Build main server for linux/arm64 in Docker

```bash
mkdir -p dist

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o dist/ssh-docker-bridge-linux-arm64 ./cmd/server'
```

## Recommended full build commands

### For linux/amd64

```bash
mkdir -p dist

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o internal/dockerexec/relay_linux_amd64 ./cmd/relayhelper'

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o dist/ssh-docker-bridge-linux-amd64 ./cmd/server'
```

### For linux/arm64

```bash
mkdir -p dist

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o internal/dockerexec/relay_linux_arm64 ./cmd/relayhelper'

docker run --rm \
  -v "$PWD":/src \
  -w /src \
  golang:1.26 \
  /bin/sh -lc 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 /usr/local/go/bin/go build -trimpath -ldflags "-s -w" -o dist/ssh-docker-bridge-linux-arm64 ./cmd/server'
```

## Verify build outputs

Run these exact commands:

```bash
file internal/dockerexec/relay_linux_amd64 || true
file internal/dockerexec/relay_linux_arm64 || true
file dist/ssh-docker-bridge-linux-amd64 || true
file dist/ssh-docker-bridge-linux-arm64 || true
```

## Run

### Run local build on your current machine

```bash
./ssh-docker-bridge
```

### Run linux/amd64 build on an amd64 Linux machine

```bash
./dist/ssh-docker-bridge-linux-amd64
```

### Run linux/arm64 build on an arm64 Linux machine

```bash
./dist/ssh-docker-bridge-linux-arm64
```

## Trust local host key once

When the server starts, it logs an `add_host_command`. Run that exact command once so SSH clients and IDEs trust the local bridge host key.
