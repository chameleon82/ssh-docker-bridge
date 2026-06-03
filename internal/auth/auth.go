package auth

import (
	"context"
	"fmt"
	"net"
	"strings"

	gossh "golang.org/x/crypto/ssh"
)

// Request captures the minimal metadata needed to authorize a docker-backed SSH session.
type Request struct {
	ContainerName string
	SSHUser       string
	RemoteAddr    net.Addr
	PublicKey     gossh.PublicKey
	Fingerprint   string
}

// Authorizer decides whether a client may open a session for a container.
type Authorizer interface {
	Authorize(context.Context, Request) error
}

// AllowAllAuthorizer is the default implementation used for the first standalone version.
type AllowAllAuthorizer struct{}

func (AllowAllAuthorizer) Authorize(context.Context, Request) error {
	return nil
}

func NormalizeContainerName(user string) (string, error) {
	value := strings.TrimSpace(user)
	if value == "" {
		return "", fmt.Errorf("ssh username must be non-empty and match a container name")
	}
	if strings.ContainsAny(value, "\t\r\n /\\") {
		return "", fmt.Errorf("ssh username must be a single container name without spaces or path separators")
	}
	return value, nil
}
