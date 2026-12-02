package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/icinga/icinga-go-library/config"
	"github.com/icinga/icinga-go-library/notifications/jsonrpc"
	"github.com/icinga/icinga-go-library/notifications/plugin"
	"github.com/icinga/icinga-go-library/utils"
	"github.com/icinga/icinga-notifications/cmd/channel-wrapper/internal"
	baseInternal "github.com/icinga/icinga-notifications/internal"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <channel-file>\n", filepath.Base(os.Args[0]))
		os.Exit(2)
	}

	plugin.Run(new(ChannelWrapper))
}

const (
	// commandTimeout is the maximum time the command of a channel may run for a single notification.
	commandTimeout = 30 * time.Second

	// maxCommandOutput is the maximum number of bytes of the command output that are included in an error.
	maxCommandOutput = 4 << 10
)

// ChannelWrapper represents the configuration and state of a channel wrapper plugin.
type ChannelWrapper struct {
	// Name is the name of the concrete channel this wrapper is for.
	//
	// It is the base name of the channel file passed to the wrapper as its first argument. A channel file
	// is not a compiled binary but a YAML file (see [internal.YAMLFile]) that is executed by the wrapper,
	// e.g. via a shebang line. For example, "/usr/libexec/icinga-notifications/channels/slack" results in "slack".
	Name string

	// Config represents the actual config of the channel wrapper as received from the [plugin.Plugin.SetConfig] call.
	//
	// The keys of the map are the config option names as defined in the [internal.YAMLFile.Config]
	// section, and the values are the corresponding values provided by the user.
	Config map[string]any

	// file holds the parsed YAML configuration file for the channel wrapper.
	//
	// It contains the configuration options, environment variables, and
	// command to be executed. Once initialized, this field will not be
	// nil and will remain constant throughout the lifetime of the plugin.
	file *internal.YAMLFile

	// mu protects Config and the initialization of file.
	//
	// All other fields are immutable once initialized. Reading file without holding mu is safe after a
	// successful [ChannelWrapper.initialize] call, as file is only ever written once while holding mu.
	mu sync.Mutex

	// ctx is the context received via [ChannelWrapper.ReceiveEndpoint], which is canceled when the plugin shuts down.
	ctx context.Context
}

// UnmarshalJSON implements the [json.Unmarshaler] interface.
//
// The given JSON object is merged into the existing Config, so that values set
// by [plugin.PopulateDefaults] are only overridden by options that are actually
// present. A JSON null leaves the Config unchanged.
//
// Numbers are kept as [json.Number], so that large integers don't lose precision by being converted to
// float64, and are resolved in macros exactly as configured (see [internal.Resolver]).
func (cw *ChannelWrapper) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var cfg map[string]any
	if err := dec.Decode(&cfg); err != nil {
		return err
	}

	if cw.Config == nil {
		cw.Config = make(map[string]any, len(cfg))
	}
	maps.Copy(cw.Config, cfg)

	return nil
}

// ReceiveEndpoint implements the [plugin.RPCEndpointReceiver] interface.
func (cw *ChannelWrapper) ReceiveEndpoint(ctx context.Context, _ *jsonrpc.Endpoint) {
	cw.ctx = ctx
}

// GetInfo implements the [plugin.Plugin] interface.
func (cw *ChannelWrapper) GetInfo() *plugin.Info {
	if err := cw.initialize(); err != nil {
		fmt.Fprintf(os.Stderr, "cannot initialize channel wrapper: %v\n", err)
		os.Exit(1)
	}

	return &plugin.Info{
		Name:                     cw.Name,
		Version:                  baseInternal.Version.Version,
		Author:                   "Icinga GmbH",
		SupportedRequestVersions: []plugin.RequestVersion{plugin.RequestVersionV1},
		ConfigAttributes:         cw.file.Config,
	}
}

// SetConfig implements the [plugin.Plugin] interface.
func (cw *ChannelWrapper) SetConfig(jsonStr json.RawMessage) error {
	if err := cw.initialize(); err != nil {
		return fmt.Errorf("cannot initialize channel wrapper: %w", err)
	}

	tmp := &ChannelWrapper{file: cw.file, Name: cw.Name}
	if err := plugin.PopulateDefaults(tmp); err != nil {
		return err
	}

	if err := tmp.UnmarshalJSON(jsonStr); err != nil {
		return fmt.Errorf("error unmarshaling configuration: %w", err)
	}

	var unknownKeys []string
	for key := range tmp.Config {
		if !cw.file.HasOption(key) {
			unknownKeys = append(unknownKeys, key)
		}
	}

	var errs []error
	if len(unknownKeys) > 0 {
		slices.Sort(unknownKeys)
		errs = append(errs, fmt.Errorf("unknown configuration options: %s", strings.Join(unknownKeys, ", ")))
	}

	var missingRequired []string
	checkUnset := func(o plugin.ConfigOptionCommon, required bool) {
		// An empty string is treated like an unset option.
		if v, ok := tmp.Config[o.Name]; !ok || v == nil || v == "" {
			if required {
				missingRequired = append(missingRequired, o.Name)
			} else {
				// Make unset optional options known to the resolver, so that macros referencing them resolve
				// to an empty string, while macros with typos in the option name are still reported as unknown.
				tmp.Config[o.Name] = nil
			}
		}
	}

	for _, o := range cw.file.Config {
		parentValue := tmp.Config[o.Name]
		checkUnset(o.ConfigOptionCommon, o.Required)

		for _, child := range o.Children {
			// A required child only has to be set if it is actually shown for the selected parent value.
			checkUnset(child.ConfigOptionCommon, child.Required && isChildActive(child, parentValue))
		}
	}

	if len(missingRequired) > 0 {
		slices.Sort(missingRequired)
		errs = append(errs, fmt.Errorf("missing required configuration options: %s", strings.Join(missingRequired, ", ")))
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	cw.mu.Lock()
	cw.Config = tmp.Config
	cw.mu.Unlock()

	return nil
}

// SendNotification implements the [plugin.Plugin] interface.
func (cw *ChannelWrapper) SendNotification(req *plugin.NotificationRequest) (*plugin.DeliveryResult, error) {
	if req.Version != plugin.RequestVersionV1 {
		return nil, fmt.Errorf("unsupported notification request version %d, expected %d", req.Version, plugin.RequestVersionV1)
	}

	cw.mu.Lock()
	cfg := cw.Config
	cw.mu.Unlock()

	resolver, err := internal.NewResolver(bytes.NewReader(req.Payload), cfg)
	if err != nil {
		return nil, err
	}

	envVars, err := cw.file.Env.Render(resolver)
	if err != nil {
		return nil, err
	}

	argv, err := cw.file.Command.RenderArgs(resolver)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(cw.ctx, commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, cw.file.Command.Path, argv...) // #nosec G204
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), envVars...)
	// Run the command in its own process group and kill the whole group on timeout, not just the command itself.
	// Otherwise, processes started by the command, e.g. by a shell or a script, would keep running after it is killed.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// Keep one byte more than we print, so EllipsizeBytes still notices the output was too long and adds the ellipsis.
	// The same buffer is used for both stdout and stderr, so exec uses only one copying goroutine and never calls
	// Write concurrently, and the output of both streams stays interleaved, just like with cmd.CombinedOutput().
	out := &limitedBuffer{N: maxCommandOutput + 1}
	cmd.Stdout = out
	cmd.Stderr = out

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("command timed out after %s: %w", commandTimeout, err)
		}
		output := bytes.TrimSpace(out.buf.Bytes())
		if len(output) == 0 {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, utils.EllipsizeBytes(string(output), maxCommandOutput))
	}

	return nil, nil
}

// initialize loads and validates the channel file given as the wrapper's first argument, see [internal.YAMLFile].
//
// The file is only loaded on the first successful call, all subsequent calls are no-ops. It is
// safe to call concurrently, and is called lazily by both GetInfo and SetConfig.
func (cw *ChannelWrapper) initialize() error {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	if cw.file != nil {
		return nil
	}

	var yamlFile internal.YAMLFile
	if err := config.FromYAMLFile(os.Args[1], &yamlFile); err != nil {
		return fmt.Errorf("error reading configuration: %w", err)
	}

	cw.file = &yamlFile
	cw.Name = filepath.Base(os.Args[1])

	return nil
}

// limitedBuffer is an io.Writer that keeps at most N bytes and silently discards everything beyond that.
//
// It always reports the full input length as written so that the command's output copying goroutine
// keeps draining the pipe and the command never blocks on a full pipe or gets a short-write error.
type limitedBuffer struct {
	N   int
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if remaining := b.N - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

// isChildActive reports whether the given child option is shown for the given value of its parent option.
//
// A child without [plugin.ChildOption.ParentValues] is always active. Otherwise, it is active if the
// parent value matches one of the ParentValues (see [valuesEqual]). An unset parent matches nothing.
func isChildActive(child plugin.ChildOption, parentValue any) bool {
	if len(child.ParentValues) == 0 {
		return true
	}
	if parentValue == nil {
		return false
	}

	return slices.ContainsFunc(child.ParentValues, func(pv any) bool { return valuesEqual(parentValue, pv) })
}

// valuesEqual reports whether a config value received via JSON equals a value from the channel file's YAML.
//
// The two sides have different Go types for the same value: JSON numbers are [json.Number] (see
// [ChannelWrapper.UnmarshalJSON]), while YAML numbers are e.g. uint64 or float64. Hence, the values are
// compared by their string representation, and numerically if both are numbers, so that 3 equals 3.0.
func valuesEqual(a, b any) bool {
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
	if as == bs {
		return true
	}

	af, aErr := strconv.ParseFloat(as, 64)
	bf, bErr := strconv.ParseFloat(bs, 64)

	return aErr == nil && bErr == nil && af == bf
}
