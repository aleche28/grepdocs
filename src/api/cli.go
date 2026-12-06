package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"grepdocs/api/config"
	"grepdocs/api/database"
)

const usageText = `usage: grepdocs [command]

  (none)               start the API server
  migrate              apply pending database migrations, then exit
  migrate version      print the schema version: a number, "N (dirty)" or "none"
  migrate force <v>    record version <v> as clean without running any migration
                       (-1: no version); only after checking the schema is really at <v>
  help                 print this help

The migrate commands read only DATABASE_URL.
`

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
	case "migrate":
		return migrateCommand(ctx, args[1:])
	case "help", "-h", "--help":
		fmt.Print(usageText)
		return nil
	default:
		return usageError(fmt.Sprintf("unknown command %q", args[0]))
	}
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
