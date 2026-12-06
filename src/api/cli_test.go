package main

import (
	"errors"
	"strings"
	"testing"
)

// TestRunUsageErrors checks that a command line the binary doesn't understand is a usageError,
// which main turns into exit code 2. Every case fails before reading the environment or
// connecting to a database, so none needs one.
func TestRunUsageErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"migarte"}, `unknown command "migarte"`},
		{[]string{"migrate", "versions"}, `unknown migrate command "versions"`},
		{[]string{"migrate", "version", "now"}, "migrate version takes no arguments"},
		{[]string{"migrate", "force"}, "migrate force takes one version"},
		{[]string{"migrate", "force", "3", "4"}, "migrate force takes one version"},
		{[]string{"migrate", "force", "three"}, `the version must be a number, not "three"`},
	}
	for _, tc := range tests {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			err := run(t.Context(), tc.args)
			var usage usageError
			if !errors.As(err, &usage) {
				t.Fatalf("run(%q) = %v, want a usageError", tc.args, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run(%q) = %q, want it to contain %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestRunHelp(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		if err := run(t.Context(), []string{arg}); err != nil {
			t.Errorf("run(%q) = %v, want nil", arg, err)
		}
	}
}

// A force with a negative version is a valid command line: the database package refuses
// versions below -1, so only the arguments are checked here.
func TestMigrateActionAcceptsValidArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"version"}, {"force", "3"}, {"force", "-1"}} {
		action, err := migrateAction(args)
		if err != nil || action == nil {
			t.Errorf("migrateAction(%q) = %v, %v; want an action", args, action != nil, err)
		}
	}
}
