package main

import (
	"strconv"
	"time"

	"libs/backend/shared/util"
)

const (
	envPort                   = "FS_PORT"
	envShutdownTimeoutSeconds = "FS_SHUTDOWN_TIMEOUT_SECONDS"
	envAppVersion             = "APP_VERSION"

	defaultPort            = "8080"
	defaultShutdownTimeout = 10 * time.Second
)

// Config is the whole environment this process reads. It holds no secret: the
// service connects to nothing.
type Config struct {
	Address         string
	ShutdownTimeout time.Duration
	Version         string
}

func configFromEnvironment() Config {
	config := Config{
		Address:         ":" + util.GetEnvOrDefault(envPort, defaultPort),
		ShutdownTimeout: defaultShutdownTimeout,
		Version:         util.GetEnvOrDefault(envAppVersion, ""),
	}
	if seconds, err := strconv.Atoi(util.GetEnvOrDefault(envShutdownTimeoutSeconds, "")); err == nil && seconds > 0 {
		config.ShutdownTimeout = time.Duration(seconds) * time.Second
	}
	return config
}
