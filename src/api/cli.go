package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"grepdocs/api/config"
	"grepdocs/api/database"
)

const usageText = `usage: grepdocs [command]

  (none)               start the API server
  healthcheck          exit 0 if the running server is ready (GET /api/health/ready),
                       1 otherwise, saying what failed; for the image's HEALTHCHECK
  migrate              apply pending database migrations, then exit
  migrate version      print the schema version: a number, "N (dirty)" or "none"
  migrate force <v>    record version <v> as clean without running any migration
                       (-1: no version); only after checking the schema is really at <v>
  version              print the version and the commit it was built from
  help                 print this help

The migrate commands read only DATABASE_URL; healthcheck and version read nothing.
`

const (
	// healthcheckTimeout is longer than the readiness timeout (2s), so the server's 503 naming
	// what failed arrives first, and shorter than the image's HEALTHCHECK --timeout
	healthcheckTimeout      = 3 * time.Second
	maxHealthcheckBodyBytes = 4 << 10
)

// usageError is a command line the binary doesn't understand: main prints it with the usage
// text and exits with 2, the usual code for wrong usage
type usageError string

func (e usageError) Error() string { return string(e) }

// run starts the server without arguments, or runs the command they name
func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return serve(ctx)
	}
	switch args[0] {
	case "healthcheck":
		return healthcheckCommand(ctx, args[1:])
	case "migrate":
		return migrateCommand(ctx, args[1:])
	case "version":
		if len(args) > 1 {
			return usageError("version takes no arguments")
		}
		fmt.Println("grepdocs", versionString())
		return nil
	case "help", "-h", "--help":
		fmt.Print(usageText)
		return nil
	default:
		return usageError(fmt.Sprintf("unknown command %q", args[0]))
	}
}

func healthcheckCommand(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return usageError("healthcheck takes no arguments")
	}
	return healthcheck(ctx, fmt.Sprintf("http://127.0.0.1:%d/api/health/ready", serverPort))
}

// healthcheck asks the server at url whether it is ready: nil on a 200, otherwise an error saying
// why, which Docker keeps for `docker inspect`. That is the dependencies a 503 names, or the
// server's status and body, or why it could not be reached.
func healthcheck(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	// the default client: requests to a loopback address never go through a proxy
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// no response at all, so resp is nil: nothing listening, or no answer in time
		return fmt.Errorf("not ready: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	// bounded: the body only goes into the message
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthcheckBodyBytes))
	if err != nil {
		return fmt.Errorf("not ready: %s", resp.Status)
	}
	var envelope struct {
		Error struct {
			Details struct {
				Failed []string `json:"failed"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && len(envelope.Error.Details.Failed) > 0 {
		return fmt.Errorf("not ready: %s failed", strings.Join(envelope.Error.Details.Failed, ", "))
	}
	return fmt.Errorf("not ready: %s: %s", resp.Status, bytes.TrimSpace(body))
}

func migrateCommand(ctx context.Context, args []string) error {
	action, err := migrateAction(args)
	if err != nil {
		return err
	}
	if err := loadEnvFile(); err != nil {
		return err
	}
	databaseURL, err := config.LoadDatabase(os.Getenv)
	if err != nil {
		return err
	}
	return action(ctx, databaseURL)
}

// migrateAction checks the arguments of migrate, before anything reads the environment or
// connects to the database, and returns what to run
func migrateAction(args []string) (func(ctx context.Context, databaseURL string) error, error) {
	if len(args) == 0 {
		return database.Migrate, nil
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return nil, usageError("migrate version takes no arguments")
		}
		return printVersion, nil
	case "force":
		if len(args) != 2 {
			return nil, usageError("migrate force takes one version")
		}
		v, err := strconv.Atoi(args[1])
		if err != nil {
			return nil, usageError(fmt.Sprintf("migrate force: the version must be a number, not %q", args[1]))
		}
		return func(ctx context.Context, databaseURL string) error {
			return database.Force(ctx, databaseURL, v)
		}, nil
	default:
		return nil, usageError(fmt.Sprintf("unknown migrate command %q", args[0]))
	}
}

// printVersion writes the version alone to stdout, for scripts; logs go to stderr
func printVersion(ctx context.Context, databaseURL string) error {
	v, err := database.Version(ctx, databaseURL)
	if err != nil {
		return err
	}
	fmt.Println(v)
	return nil
}
