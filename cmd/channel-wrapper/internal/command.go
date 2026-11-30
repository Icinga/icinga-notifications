package internal

import (
	"errors"
	"fmt"

	"github.com/icinga/icinga-go-library/utils"
)

type (
	// Command is the executable a channel wrapper runs for each notification, together with its arguments.
	//
	// See https://icinga.com/docs/icinga-notifications/latest/doc/11-Channel-Wrapper/#command for details.
	Command struct {
		Path string   // Path or name of the executable, always non-empty once loaded.
		args []cmdArg // Arguments in the order they are passed to the executable.
	}

	// cmdArg is a single element of a [Command]'s argument list.
	//
	// When rendered, it yields the key (if set) followed by the value with its macros resolved (if set), or
	// nothing at all if setIf evaluates to false. A scalar element of the command array has only a value.
	cmdArg struct {
		key   string     // Literal argument such as a flag, passed as-is without resolving macros.
		value string     // Argument following Key, may contain macros. Empty means no value is passed.
		setIf *Condition // Optional condition, the argument is skipped entirely if it evaluates to false.
	}
)

// RenderArgs renders the arguments of the command into a slice of strings, resolving any macros in the process.
//
// The result doesn't include [Command.Path], i.e. it is meant to be passed as the args of [os/exec.Command].
func (c *Command) RenderArgs(r *Resolver) ([]string, error) {
	var result []string
	for i, arg := range c.args {
		rendered, err := arg.render(r)
		if err != nil {
			return nil, fmt.Errorf("command[%d]: %w", i+1, err)
		}
		result = append(result, rendered...)
	}

	return result, nil
}

// loadFromConfig loads the command configuration from the given slice.
//
// It expects the first element to be the command path, followed by any number of arguments.
func (c *Command) loadFromConfig(config []any) error {
	if len(config) == 0 {
		return errors.New("command must not be empty")
	}

	var tmp Command
	path, ok := config[0].(string)
	if !ok || path == "" {
		return fmt.Errorf("command[0]: executable path must be a non-empty string, got %#v", config[0])
	}
	tmp.Path = path

	for i, raw := range config[1:] {
		var (
			arg cmdArg
			err error
		)
		if m, ok := raw.(map[string]any); ok {
			arg, err = parseCmdArg(m)
		} else {
			arg.value, err = parseArgValue(raw)
		}
		if err != nil {
			return fmt.Errorf("command[%d]: %w", i+1, err)
		}

		tmp.args = append(tmp.args, arg)
	}

	*c = tmp

	return nil
}

// render renders the command argument into zero, one or two strings (Key and Value), resolving any macros in
// the process. It returns nil if SetIf evaluates to false.
func (arg *cmdArg) render(r *Resolver) ([]string, error) {
	if arg.setIf != nil {
		ok, err := arg.setIf.Evaluate(r)
		if err != nil {
			return nil, fmt.Errorf("error evaluating 'set_if' condition: %w", err)
		}
		if !ok {
			return nil, nil
		}
	}

	var result []string
	if arg.key != "" {
		result = append(result, arg.key)
	}

	if arg.value != "" {
		resolvedValue, err := r.ResolveMacros(arg.value)
		if err != nil {
			return nil, fmt.Errorf("error resolving argument value: %w", err)
		}
		result = append(result, resolvedValue)
	}

	return result, nil
}

// parseCmdArg parses a command argument given in its map form, i.e. with the fields key, value and set_if.
func parseCmdArg(m map[string]any) (cmdArg, error) {
	var arg cmdArg
	// Iterate in key order, so that the reported error doesn't depend on Go's
	// random map iteration order if the argument has multiple problems.
	for field, v := range utils.IterateOrderedMap(m) {
		switch field {
		case "key":
			key, ok := v.(string)
			if !ok || key == "" {
				return cmdArg{}, fmt.Errorf("'key' must be a non-empty string, got %#v", v)
			}
			arg.key = key
		case "value":
			value, err := parseArgValue(v)
			if err != nil {
				return cmdArg{}, fmt.Errorf("'value' %w", err)
			}
			arg.value = value
		case "set_if":
			setIf, ok := v.(string)
			if !ok {
				return cmdArg{}, fmt.Errorf("'set_if' must be a string, got %T", v)
			}
			cond, err := ParseCondition(setIf)
			if err != nil {
				return cmdArg{}, fmt.Errorf("invalid 'set_if': %w", err)
			}
			arg.setIf = cond
		default:
			return cmdArg{}, fmt.Errorf("unknown field %q (allowed: key, value, set_if)", field)
		}
	}

	if arg.key == "" && arg.value == "" {
		return cmdArg{}, errors.New("argument must have a 'key' or a 'value'")
	}

	return arg, nil
}

// parseArgValue converts a scalar YAML value into a macro string and checks that all its macros are closed.
func parseArgValue(v any) (string, error) {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case bool, int, int64, uint64, float64:
		s = fmt.Sprint(x)
	default:
		return "", fmt.Errorf("must be a string, number or bool, got %T", v)
	}

	if hasUnclosedMacro(s) {
		return "", fmt.Errorf("missing closing '$' in %q", s)
	}

	return s, nil
}
