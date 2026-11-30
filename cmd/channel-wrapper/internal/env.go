package internal

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// envNamePattern is a regular expression pattern that defines valid environment variable names.
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Environment holds the environment variables passed to the executable of a [Command].
//
// It is configured as a YAML map in the `environment` section of the channel's configuration file, mapping
// variable names to values. Values may contain macros such as $config.token$, which are resolved for each
// notification just like command arguments (see [Resolver]). The executable inherits the environment of
// the wrapper process, and these variables are added to it, overriding inherited variables of the same name.
//
// Since command line arguments are visible to other users on the same host (e.g. via ps), secrets such as
// API tokens should be passed via environment variables rather than as command arguments.
//
// Example:
//
//	environment:
//	  API_TOKEN: $config.token$
//	  SEVERITY: $incident.severity$
type Environment map[string]string

// Validate checks that all environment variable names are valid and that all macros in the values are closed.
//
// Errors only name the affected variables, not their values, as those might contain secrets.
func (env Environment) Validate() error {
	var invalidNames, invalidValues []string
	for name, value := range env {
		if !envNamePattern.MatchString(name) {
			invalidNames = append(invalidNames, name)
		}
		if hasUnclosedMacro(value) {
			invalidValues = append(invalidValues, name)
		}
	}

	var errs []error
	if len(invalidNames) > 0 {
		slices.Sort(invalidNames)
		errs = append(errs, fmt.Errorf(
			"invalid environment variable names: %s",
			strings.Join(invalidNames, ", "),
		))
	}

	if len(invalidValues) > 0 {
		slices.Sort(invalidValues)
		errs = append(errs, fmt.Errorf(
			"missing closing '$' in the values of environment variables: %s",
			strings.Join(invalidValues, ", "),
		))
	}

	return errors.Join(errs...)
}

// Render resolves the macros of all values and returns the variables in the "NAME=value" form expected by exec.Cmd.Env.
func (env Environment) Render(r *Resolver) ([]string, error) {
	result := make([]string, 0, len(env))
	for name, value := range env {
		resolved, err := r.ResolveMacros(value)
		if err != nil {
			return nil, fmt.Errorf("environment variable %q: %w", name, err)
		}
		result = append(result, name+"="+resolved)
	}

	return result, nil
}
