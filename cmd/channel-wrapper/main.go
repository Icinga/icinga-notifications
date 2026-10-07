package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/shlex"
	"github.com/icinga/icinga-go-library/config"
	"github.com/icinga/icinga-go-library/notifications/event"
	"github.com/icinga/icinga-go-library/notifications/jsonrpc"
	"github.com/icinga/icinga-go-library/notifications/plugin"
	"github.com/icinga/icinga-notifications/internal"
	"go.uber.org/zap/zapcore"
)

func main() {
	f, err := os.OpenFile("app.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	log.SetOutput(f)

	channelName := filepath.Base(os.Args[1])

	plugin.Run(&ChannelWrapper{Name: channelName})
}

// Environment represents a map of environment variables that are passed to the plugin when it is executed.
//
// The env values can contain template references, which will be resolved before passing them to the executable.
type Environment map[string]string

// Command arguments represent a command to be executed, which can be either a string or an array of any type.
// The command name itself is also regarded as an argument.
// Arguments that do not have values or do not possess a condition are saved as keys, and the rest becomes nil.
//
// If the command is a string, then it will be executed as-is after template references have been resolved.
//
// If the command is an array, then we can assume and also enforce that the first element is the command to be
// executed, and the rest are its arguments. In this case, the arguments might be a mix of strings and other types,
// which will be evaluated and converted to their final value before being passed to the command. For example, an
// argument could be of the following form:
//
// -
//
//	key: "--some-arg"
//	value:" "{{ .some_condition }}"
//	set_if: "{{ .some_condition }}"
//
// In this case, the argument needs a complex evaluation of the `set_if` condition, and if it evaluates to true,
// then the argument with key "--some-arg" and its resolved value will be passed to the command at the exact position
// where it was defined in the array. If the `set_if` condition evaluates to false, then the argument will be
// skipped and not passed to the command at all.
//
// However, if the argument is not of the above form, then the only evaluation that will be done is the resolution
// of any template references in the argument value (if any), and nothing else.

// Value stores all segments of the value, which can be plenty
// It is both for simple values like "curl", and for complex ones with variables,
// in which case it also preserves the surrounding text of a value,
// e.g. localhost:$config.port$ becomes a template of localhost, [config, port]
type Value []Segment

func (v Value) isComposite() bool {
	return len(v) > 1
}

// Segment is plain text, or a variable that is stored as an array of strings to accomodate nested vars
type Segment struct {
	Literal      string   `yaml:"text"`
	VariablePath []string `yaml:"variable"` // a format of ["config", "username"]
}

// Fast check if it is a variable at hand or not, useful for command compilation
// where it is required to either pick saved argument as-is or fill it with data if it is a variable
func (s Segment) isVariable() bool {
	return s.VariablePath != nil
}

// so key and set if are only for nested arguments, value ever present
// in case of a nonconditional argument, only val exists; keys for now are not eligible to be conditional
// the val has to be checked if it is a text or a variable which is what Value struct is for
// the setif gets to be empty or a variable by itself so it is easy to compare to val variable
type cmdArg struct {
	key   string   `yaml:"key"`    // only for map[string] type arguments
	value Value    `yaml:"value"`  // the most important ever-present thing
	setIf []string `yaml:"set_if"` // path to var like ["config", "username"] or nil
}

// ChannelWrapper represents the configuration and state of a channel wrapper plugin.
type ChannelWrapper struct {
	file          *YAMLFile
	Name          string
	OptionsByName map[string]plugin.ConfigOption
	// Config represents the actual config of the channel wrapper as received from the [plugin.SetConfig] call.
	//
	// The keys of the map are the config option names as defined in the [YAMLFile.Config] section, and the
	// values are the corresponding values provided by the user.
	Config      map[string]any
	CommandArgs []cmdArg
	EnvTmpls    []cmdArg

	mu sync.Mutex

	ctx context.Context
	rep *jsonrpc.Endpoint
}

// ReceiveEndpoint implements the [plugin.RPCEndpointReceiver] interface.
func (ch *ChannelWrapper) ReceiveEndpoint(ctx context.Context, ep *jsonrpc.Endpoint) {
	ch.ctx = ctx
	ch.rep = ep
}

// GetInfo implements the [plugin.Plugin] interface.
func (ch *ChannelWrapper) GetInfo() *plugin.Info {
	// First-time setup loads channel configuration from the file on startup
	if err := ch.initialize(); err != nil {
		panic(err)
	}

	return &plugin.Info{
		Name:                     ch.Name,
		Version:                  internal.Version.Version,
		Author:                   "Icinga GmbH",
		SupportedRequestVersions: []plugin.RequestVersion{plugin.RequestVersionV1},
		ConfigAttributes:         ch.file.Config,
	}
}

// SetConfig implements the [plugin.Plugin] interface.
func (ch *ChannelWrapper) SetConfig(jsonStr json.RawMessage) error {
	if err := ch.initialize(); err != nil {
		return fmt.Errorf("could not initialize channel wrapper: %w", err)
	}

	var tmp ChannelWrapper
	if err := plugin.PopulateDefaults(&tmp); err != nil {
		return err
	}

	var incomingConfig map[string]any
	if err := json.Unmarshal(jsonStr, &incomingConfig); err != nil {
		return fmt.Errorf("error unmarshaling configuration: %w", err)
	}

	currentConfig := tmp.OptionsByName

	var errs []error

	// Every key in the JSON must be a known option with the right type
	for key := range incomingConfig {
		if _, ok := currentConfig[key]; !ok {
			errs = append(errs, fmt.Errorf("unknown option %q", key))
		}
	}

	// Every required option must be present
	for _, o := range currentConfig {
		if _, ok := incomingConfig[o.Name]; o.Required && !ok {
			errs = append(errs, fmt.Errorf("missing required option %q", o.Name))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	ch.mu.Lock()
	defer ch.mu.Unlock()

	ch.Config = incomingConfig

	return nil
}

// SendNotification implements the [plugin.Plugin] interface.
func (ch *ChannelWrapper) SendNotification(req *plugin.NotificationRequest) (*plugin.DeliveryResult, error) {
	// Parse message and have it contain everything necessary
	payload, err := req.PayloadAs[plugin.PayloadV1]()
	if err != nil {
		return nil, err
	}

	ch.mu.Lock()
	channelConfig := ch.Config
	cmdArgs := ch.CommandArgs
	ch.mu.Unlock()

	raw, err := json.Marshal(payload) // struct → JSON bytes
	if err != nil {
		_ = ch.rep.NotifyLog(ch.ctx, zapcore.ErrorLevel, "Could not encode payload:", "error", fmt.Sprintf("%v", err))
		return nil, fmt.Errorf("could not encode payload: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw)) // decoder reading those bytes
	dec.UseNumber()                              // keep numbers as text
	var payloadDecoded map[string]any
	err = dec.Decode(&payloadDecoded) // bytes → map[string]any
	if err != nil {
		_ = ch.rep.NotifyLog(ch.ctx, zapcore.ErrorLevel, "Could not decode payload:", "error", fmt.Sprintf("%v", err))
		return nil, fmt.Errorf("could not decode payload: %w", err)
	}

	// A map to hold all data that belongs to the notification
	data := map[string]any{
		"config":       channelConfig,  // from the form
		"notification": payloadDecoded, // from the system
	}
	// Fill in command arguments template
	argvs, err := renderCommand(cmdArgs, data)
	if err != nil {
		_ = ch.rep.NotifyLog(ch.ctx, zapcore.ErrorLevel, "Error assembling command",
			"error", fmt.Sprintf("%v", err))
		return nil, fmt.Errorf("error rendering command arguments: %w", err)
	}

	// Fill in environmental templates
	envVars, err := renderCommand(ch.EnvTmpls, data)
	if err != nil {
		_ = ch.rep.NotifyLog(ch.ctx, zapcore.ErrorLevel, "Error assembling environmental variables",
			"error", fmt.Sprintf("%v", err))
		return nil, fmt.Errorf("error rendering env vars: %w", err)
	}

	ctx, cancel := context.WithTimeout(ch.ctx, 30*time.Second)
	var cmd *exec.Cmd
	defer cancel()

	log.Println("Executing command for: ", ch.Name)
	log.Println("Command: ", strings.Join(argvs, " "))
	log.Println("Envs: ", strings.Join(envVars, " "))

	// If the set only consists of one key, it means the command has no arguments
	if len(argvs) == 1 {
		cmd = exec.CommandContext(ctx, argvs[0]) // #nosec G204
	} else {
		cmd = exec.CommandContext(ctx, argvs[0], argvs[1:]...) // #nosec G204
	}

	cmd.Env = append(os.Environ(), envVars...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = ch.rep.NotifyLog(ch.ctx, zapcore.ErrorLevel, "Error executing command", "error", fmt.Sprintf("%v", err))
		return nil, fmt.Errorf("command failed: %w\n, %s", err, out)
	}

	return nil, nil
}

func (ch *ChannelWrapper) initialize() error {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if ch.file != nil {
		return nil
	}

	var yamlFile YAMLFile
	// Read configuration from file, validation included
	args := os.Args[1:]
	err := config.FromYAMLFile(args[0], &yamlFile)
	if err != nil {
		return fmt.Errorf("error reading configuration: %w", err)
	}
	// Make the config easily addressable by name, not by obscure number
	byName := make(map[string]plugin.ConfigOption, len(yamlFile.Config))
	for _, option := range yamlFile.Config {
		byName[option.Name] = option
	}
	ch.OptionsByName = byName

	// Prepare command from file: check arguments' types and create templates for each one.
	// It parses both normal and nested arguments. Command is always a set of key, value and set_if;
	// in case of normal argument, it becomes the key, the rest of the fields are skipped
	// in case of a nested argument, the key and the value are saved along with possible condition.
	// That also means that the configuration cannot have multiple key-value pairs in a single YAML entry.
	// Single line command is accepted as well, becoming the sole key and parsed additionally when
	// notification is sent.
	rawArgs := yamlFile.Command
	var preparedArgs []cmdArg
	if len(rawArgs) == 1 {
		if s, ok := rawArgs[0].(string); ok {
			preparedArgs, err = prepareStringCommand(s)
			if err != nil {
				return fmt.Errorf("error preparing command arguments: %w", err)
			}
		} else {
			return fmt.Errorf("expected string command")
		}
	} else {
		preparedArgs, err = prepareArrayCommand(rawArgs)
	}

	if err != nil {
		return fmt.Errorf("error preparing command: %w", err)
	}

	// Environmental variables are also parsed as templates
	// But since they do not contain maps, it is a separate, smaller function
	rawEnv := yamlFile.Environment
	envTmpls, err := rawEnv.prepare()
	if err != nil {
		return fmt.Errorf("error preparing environmental variables: %w", err)
	}

	ch.file = &yamlFile
	ch.CommandArgs = preparedArgs
	ch.EnvTmpls = envTmpls

	return nil
}

// YAMLFile represents the structure of the YAML configuration file for the channel wrapper.
type YAMLFile struct {
	Config      []plugin.ConfigOption `yaml:"config"`
	Environment Environment           `yaml:"environment"`
	Command     []any                 `yaml:"command"`
}

func (y *YAMLFile) Validate() error {
	var errs []error

	// For validation, test data is used for purposes of a dry-run
	testConfig := make(map[string]any)
	for _, v := range y.Config {
		switch v.Type {
		case "number":
			testConfig[v.Name] = 10
		default:
			testConfig[v.Name] = "test_val"
		}
	}

	// Extensive test payload
	startedAt := time.Date(2026, time.November, 3, 14, 30, 0, 0, time.UTC)
	eventTime := startedAt.Add(12 * time.Minute)
	testPayload := &plugin.PayloadV1{
		Contact: &plugin.Contact{
			FullName: "Jane Doe",
			Addresses: []*plugin.Address{
				{Type: "email", Address: "jane.doe@example.com"},
				{Type: "webhook", Address: "https://hooks.example.com/icinga"},
			},
		},
		Object: &plugin.Object{
			Name:    "web-01.example.com!disk /",
			Url:     "https://icinga.example.com/icingaweb2/icingadb/service?name=disk%20%2F&host.name=web-01.example.com",
			Sources: []string{"Icinga 2 Master"},
			Tags: map[string]string{
				"host":    "web-01.example.com",
				"service": "disk /",
			},
		},
		Incident: &plugin.Incident{
			Severity:       event.SeverityCritical,
			IsMuted:        false,
			IsRecovered:    false,
			Message:        "DISK CRITICAL - free space: / 512 MiB (2% inode=85%)",
			Summary:        "Disk / is almost full",
			StartedAt:      startedAt,
			Managed:        true,
			ManagedBy:      "John Smith",
			OpenedBySource: "Icinga 2 Master",
		},
		Event: &plugin.Event{
			Type:    "state",
			Time:    eventTime,
			Summary: "Disk / is almost full",
			Message: "DISK CRITICAL - free space: / 512 MiB (2% inode=85%)",
		},
		Summary: "[web-01.example.com!disk /] Incident opened: Disk / is almost full",
		Body: "A new incident has been opened by Icinga 2 Master for web-01.example.com!disk /.\n\n" +
			"Severity:    critical\n" +
			"Opened:      2026-11-03 14:30:00 +0000\n" +
			"Responsible: John Smith\n" +
			"Details:     https://icinga.example.com/icingaweb2/icingadb/service?name=disk%20%2F&host.name=web-01.example.com\n\n" +
			"DISK CRITICAL - free space: / 512 MiB (2% inode=85%)",
	}

	testData := &map[string]any{
		"config":       testConfig,
		"notification": testPayload,
	}
	log.Println("testing", testData)
	// Check configuration has no duplicate or empty entries
	known := make(map[string]bool, len(y.Config))
	for i, o := range y.Config {
		switch {
		case o.Name == "":
			errs = append(errs, fmt.Errorf("config[%d]: name is empty", i))
		case known[o.Name]:
			errs = append(errs, fmt.Errorf("config[%d]: duplicate name %q", i, o.Name))
		default:
			known[o.Name] = true
		}
	}

	// Check environment variables are written correctly
	// Check whether command/script exists at all and can be run
	if len(y.Command) > 0 {
		cmd := y.Command[0]

		if len(y.Command) == 1 { // a string was passed
			splitArgs := strings.Split(fmt.Sprintf("%v", y.Command[0]), " ")
			if len(splitArgs) < 1 {
				errs = append(errs, fmt.Errorf("no command specified"))
			}
			cmd = splitArgs[0]
		}

		// Check if command is executable
		_, err := exec.LookPath(fmt.Sprint(cmd)) // #nosec G204
		if err != nil {
			errs = append(errs, fmt.Errorf("command not found: %v", err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%v", errs)
	}

	return nil
}

// Look into environment variables, check invalid characters, turn into templates
func (env Environment) prepare() ([]cmdArg, error) {
	out := make([]cmdArg, len(env))
	for name, val := range env {
		c := cmdArg{
			"",
			nil,
			nil,
		}
		if !isValidName(name) {
			return nil, fmt.Errorf("env %q: invalid variable name", name)
		}
		v, err := resolveStringToValue(val)
		if err != nil {
			return nil, fmt.Errorf("env %q: %w", name, err)
		}
		if v != nil {
			c.value = v
		}
		out = append(out, c)
	}

	return out, nil
}

func isValidName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

// this one breaks down a string command into individual arguments and assembles them into
// array of command arguments
func prepareStringCommand(s string) ([]cmdArg, error) {
	var commandArguments []cmdArg
	commandArgument := cmdArg{
		"",
		nil,
		nil,
	}

	args, err := shlex.Split(s)
	if err != nil {
		return nil, fmt.Errorf("failed to split command arguments: %w", err)
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("no command specified")
	}

	for _, arg := range args {
		a, err := resolveStringToValue(arg)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve argument macros: %w", err)
		}
		if a != nil {
			commandArgument.value = a
		}

		commandArguments = append(commandArguments, commandArgument)
	}

	return commandArguments, nil
}

// this one takes array of yaml arguments and turns it into an array of command arguments
func prepareArrayCommand(a []any) ([]cmdArg, error) {
	log.Println("Preparing array command")
	var commandArguments []cmdArg
	commandArgument := cmdArg{
		"",
		nil,
		nil,
	}

	for i, arg := range a {
		log.Println("Cmd arg: ", arg)
		switch v := arg.(type) {
		case map[string]any:
			// Reject typos like "setif" or "valeu" instead of silently ignoring them.
			for field := range v {
				if field != "key" && field != "value" && field != "set_if" {
					return nil, fmt.Errorf("arg %d: unknown field %q (allowed: key, value, set_if)", i, field)
				}
			}
			key, ok := v["key"].(string)
			if !ok {
				return nil, fmt.Errorf("arg %d: key is not a string", i)
			}
			commandArgument.key = key

			val, err := toString(v["value"])
			if err != nil {
				return nil, fmt.Errorf("arg %d: value could not be converted: %w", i, err)
			}
			parsedVal, err := resolveStringToValue(val)
			if err != nil {
				return nil, fmt.Errorf("arg %d: value could not be parsed: %w", i, err)
			}
			if parsedVal != nil {
				commandArgument.value = parsedVal
			}

			setIf, err := toString(v["set_if"])
			if err != nil {
				return nil, fmt.Errorf("arg %d: value could not be converted: %w", i, err)
			}
			parsedSetIf, err := resolveStringToValue(setIf)
			if err != nil {
				return nil, fmt.Errorf("arg %d: set_if could not be parsed: %w", i, err)
			}
			if len(parsedSetIf) > 1 {
				commandArgument.setIf = parsedSetIf[0].VariablePath
			} else {
				return nil, fmt.Errorf("arg %d: set_if syntax invalid", i)
			}

			commandArguments = append(commandArguments, commandArgument)
		case string:
			parsedVal, err := resolveStringToValue(v)
			if err != nil {
				return nil, fmt.Errorf("arg %d: value could not be parsed: %w", i, err)
			}
			if parsedVal != nil {
				commandArgument.value = parsedVal
			}
		default:
			parsed, err := toString(v)
			if err != nil {
				return nil, fmt.Errorf("arg %d: value could not be converted: %w", i, err)
			}
			commandArgument.value = Value{Segment{Literal: parsed}}
		}
		commandArguments = append(commandArguments, commandArgument)
	}

	return commandArguments, nil
}

// this one evaluates command arguments and turns them into simply an array of strings
// to be fed to exec.command
func renderCommand(args []cmdArg, data map[string]any) ([]string, error) {
	var rendered []string
	var err error
	for _, a := range args {
		var segments []string
		for _, s := range a.value {
			var val string
			if s.isVariable() {
				if len(a.setIf) != 0 {
					// proceed with lookup and evaluation of the condition
					setIfVal, err := lookup(a.setIf, data)
					if err != nil {
						return nil, err
					}
					// evaluation
					if isTruthy(setIfVal) {
						val, err = lookup(s.VariablePath, data)
						if err != nil {
							return nil, err
						}
					}
				} else {
					// proceed with lookup and copypaste
					val, err = lookup(s.VariablePath, data)
					if err != nil {
						return nil, err
					}
				}
				segments = append(segments, val)
			} else {
				segments = append(segments, s.Literal)
			}
		}
		rendered = append(rendered, strings.Join(segments, ""))
	}
	return rendered, nil
}

// this one looks up variable data in the json
func lookup(path []string, data map[string]any) (string, error) {
	var curStep any = data
	for i, step := range path {
		m, ok := curStep.(map[string]any)
		if !ok {
			return "", fmt.Errorf("arg %d: no such json variable: %q", i, step)
		}
		curStep, ok = m[step]
		if !ok {
			return "", fmt.Errorf("arg %d: variable %q not found", i, step)
		}
	}
	curStepString, err := toString(curStep)
	if err != nil {
		return "", err
	}
	return curStepString, nil

}

// isTruthy decides whether the rendered set_if text means "yes".
func isTruthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", // condition rendered to nothing
		"false",      // a bool false from the config
		"0",          // a number zero
		"<no value>": // what Go's templates print for a missing map key
		return false
	}

	// Anything else ("true", "high", "yes", "1", ...) counts as yes.
	return true
}

// this thing will decide if string has macros in it and parses those macros
// accepts string, returns the "path" since it likely to be nested
// only for singular arguments, so at best 2 dollars and one array of nested stuff
func resolveStringToValue(s string) (Value, error) {
	var dollarIndexes []int
	if len(s) == 0 {
		return Value{}, nil
	}
	// get the positions of all dollars
	// without escaping because that i find hard to filter in advance
	for i, r := range s {
		if rune(r) == '$' {
			dollarIndexes = append(dollarIndexes, i)
		}
	}

	// case 1: no dollars, no variables, save the string, bye
	if len(dollarIndexes) == 0 {
		return Value{Segment{Literal: s}}, nil
	}

	// case 2: dollars, but not all closed
	if len(dollarIndexes)%2 != 0 {
		return Value{}, errors.New("invalid macro syntax")
	}

	// throw away escaped dollars from the list
	for i := 0; i < len(dollarIndexes)-1; i++ {
		startDollarIndex := dollarIndexes[i]
		endDollarIndex := dollarIndexes[i+1]

		if startDollarIndex-endDollarIndex == -1 {
			dollarIndexes = append(dollarIndexes[:i], dollarIndexes[i+2:]...)
			// delete excessive dollar since it is escaped now
			s = strings.Replace(s, "$$", "$", 1)
			// adjust other dollar positions since the string has shortened
			for j, _ := range dollarIndexes[i:] {
				dollarIndexes[j+1]--
			}
			// point at previous dollar to be able to recognize chains of 3+ dollars
			i--
		}
	}

	// there should be at best 2 dollars left, if not – i suck
	if len(dollarIndexes) != 2 {
		return Value{}, errors.New("dollar signs amount is not 2, programming side error")
	}
	variable := s[dollarIndexes[0]+1 : dollarIndexes[1]]

	path := strings.Split(variable, ".")
	log.Println("Path:", path)

	textBefore := s[0:dollarIndexes[0]]
	textAfter := s[dollarIndexes[1]+1:]

	return Value{
		Segment{Literal: textBefore}, Segment{VariablePath: path}, Segment{Literal: textAfter},
	}, nil
}

func toString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case int:
		return strconv.Itoa(x), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(x), nil
	case nil:
		return "", nil
	default:
		return "", fmt.Errorf("can't put %T into a string", v)
	}
}
