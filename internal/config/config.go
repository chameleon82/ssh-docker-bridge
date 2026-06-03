package config

import (
	"os"
	"strings"
)

type Config struct {
	BindAddress            string
	HostKeyPath            string
	HostKeyStablePath      string
	DockerBinary           string
	ShellCommand           string
	DefaultContainer       string
	LogDockerCommands      bool
	PrintHostPublicKeyHint bool
}

func FromEnv() (Config, error) {
	cfg := Config{
		BindAddress:            envOrDefault("BIND_ADDRESS", ":2222"),
		HostKeyPath:            strings.TrimSpace(os.Getenv("SSH_HOST_PRIVATE_KEY_FILE")),
		HostKeyStablePath:      strings.TrimSpace(os.Getenv("SSH_HOST_PUBLIC_KEY_FILE")),
		DockerBinary:           envOrDefault("DOCKER_BINARY", "docker"),
		ShellCommand:           envOrDefault("CONTAINER_SHELL", "/bin/sh"),
		DefaultContainer:       strings.TrimSpace(os.Getenv("DEFAULT_CONTAINER_NAME")),
		LogDockerCommands:      envBool("SSH_DOCKER_LIBRARY_LOG_COMMANDS", false),
		PrintHostPublicKeyHint: envBool("SSH_PRINT_HOST_PUBLIC_KEY_HINT", true),
	}
	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
