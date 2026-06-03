// Package main runs the standalone ssh-docker-library server.
//
// The first version keeps behavior intentionally small:
//   - listen for SSH on :2222 by default,
//   - use the SSH username as the Docker container name,
//   - allow all authenticated SSH keys unless a custom authorizer is wired in later,
//   - and start an interactive docker exec shell inside the resolved container.
package main
