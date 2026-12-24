package main

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strconv"
	"strings"
)

const (
	envPort             = "MG_PORT"
	envDatabaseURL      = "MG_DATABASE_URL"
	envApplySchema      = "MG_DB_APPLY_SCHEMA"
	envSMTPAddr         = "MG_SMTP_ADDR"
	envSMTPTLS          = "MG_SMTP_TLS"
	envSMTPUsername     = "MG_SMTP_USERNAME"
	envSMTPPassword     = "MG_SMTP_PASSWORD"
	envMailFrom         = "MG_MAIL_FROM"
	envLinkAllowedHosts = "MG_LINK_ALLOWED_HOSTS"
	envDailyLimit       = "MG_DAILY_LIMIT"
	envMonthlyLimit     = "MG_MONTHLY_LIMIT"
	envAppVersion       = "APP_VERSION"

	tlsStartTLS = "starttls"
	tlsNone     = "none"
)

// Config is the environment this process reads, resolved once at startup.
type Config struct {
	Address     string
	DatabaseURL string
	ApplySchema bool
	SMTP        SMTPAdapter
	LinkHosts   []string
	Limits      Limits
	Version     string
}

func configFromEnvironment(getenv func(string) string) (Config, error) {
	var missing []string
	required := func(name string) string {
		value := getenv(name)
		if value == "" {
			missing = append(missing, name)
		}
		return value
	}

	config := Config{
		Address:     ":" + orDefault(getenv(envPort), "8080"),
		DatabaseURL: required(envDatabaseURL),
		ApplySchema: getenv(envApplySchema) == "true",
		SMTP: SMTPAdapter{
			Addr:     required(envSMTPAddr),
			Username: getenv(envSMTPUsername),
			Password: getenv(envSMTPPassword),
		},
		Version: getenv(envAppVersion),
	}
	from := required(envMailFrom)
	for host := range strings.SplitSeq(required(envLinkAllowedHosts), ",") {
		if host = strings.TrimSpace(host); host != "" {
			config.LinkHosts = append(config.LinkHosts, host)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("empty or unset: %s", strings.Join(missing, ", "))
	}

	address, err := mail.ParseAddress(from)
	if err != nil {
		return Config{}, fmt.Errorf("%s is not an address", envMailFrom)
	}
	config.SMTP.From = address

	switch orDefault(getenv(envSMTPTLS), tlsStartTLS) {
	case tlsStartTLS:
	case tlsNone:
		config.SMTP.Plaintext = true
	default:
		return Config{}, errors.New(envSMTPTLS + " must be " + tlsStartTLS + " or " + tlsNone)
	}

	// A mistyped limit must not silently become the default: the limit is what
	// keeps the account inside its allowance.
	if config.Limits.Daily, err = limit(getenv, envDailyLimit, 100); err != nil {
		return Config{}, err
	}
	if config.Limits.Monthly, err = limit(getenv, envMonthlyLimit, 3000); err != nil {
		return Config{}, err
	}
	return config, nil
}

func limit(getenv func(string) string, name string, fallback int) (int, error) {
	value := getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil || parsed < 1 {
		return 0, fmt.Errorf("%s must be a positive number", name)
	}
	return int(parsed), nil
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func environment(name string) string { return os.Getenv(name) }
