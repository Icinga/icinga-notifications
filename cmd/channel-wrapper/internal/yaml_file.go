package internal

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/icinga/icinga-go-library/notifications/plugin"
)

// optionNamePattern defines the valid names of config options.
//
// Options are referenced in macros as $config.<name>$, so a name must not contain '.' (the path separator
// of the [Resolver]), '$' (the macro delimiter) or any other character that would make it unreferenceable.
var optionNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// YAMLFile represents the structure of the YAML configuration file for the channel wrapper.
type YAMLFile struct {
	Config     []plugin.ConfigOption `yaml:"config"`      // Config options shown to the user, see [plugin.Info.ConfigAttributes].
	Env        Environment           `yaml:"environment"` // Environment variables passed to the command.
	RawCommand []any                 `yaml:"command"`     // Unparsed command, see [Command] for its format.

	// Command is the parsed form of [YAMLFile.RawCommand], populated by [YAMLFile.Validate].
	Command Command `yaml:"-"`

	// optionNames is a set of all config option names defined in the [YAMLFile.Config] section,
	// including the names of their children.
	//
	// This is used for easy access and validation of the config options when
	// the [plugin.Plugin.SetConfig] method is called.
	optionNames map[string]struct{}
}

// HasOption reports whether a [plugin.ConfigOption] with the given name is defined, including child options.
func (yf *YAMLFile) HasOption(name string) bool {
	_, exists := yf.optionNames[name]
	return exists
}

// Validate implements the [config.Validator] interface and checks the validity of the YAML configuration file.
func (yf *YAMLFile) Validate() error {
	var errs []error

	yf.optionNames = make(map[string]struct{}, len(yf.Config))
	for i, o := range yf.Config {
		errs = append(errs, yf.registerOption(fmt.Sprintf("config[%d]", i), o.ConfigOptionCommon)...)
		for j, child := range o.Children {
			errs = append(errs, yf.registerOption(fmt.Sprintf("config[%d].children[%d]", i, j), child.ConfigOptionCommon)...)
		}
	}

	if err := yf.Env.Validate(); err != nil {
		errs = append(errs, err)
	}

	if err := yf.Command.loadFromConfig(yf.RawCommand); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

// registerOption validates the given config option and adds its name to [YAMLFile.optionNames].
//
// It is used for both top-level options and their children, which share a single namespace, as both end
// up as keys of the same flat config object. The given location is used as a prefix for error messages.
func (yf *YAMLFile) registerOption(location string, o plugin.ConfigOptionCommon) []error {
	var errs []error
	if len(o.Label) == 0 {
		errs = append(errs, fmt.Errorf("%s: label must not be empty", location))
	}

	if o.Name == "" {
		errs = append(errs, fmt.Errorf("%s: name must not be empty", location))
	} else if !optionNamePattern.MatchString(o.Name) {
		errs = append(errs, fmt.Errorf(
			"%s: invalid name %q, only letters, digits, '_' and '-' are allowed", location, o.Name,
		))
	} else if _, exists := yf.optionNames[o.Name]; exists {
		errs = append(errs, fmt.Errorf("%s: duplicate name %q", location, o.Name))
	} else {
		yf.optionNames[o.Name] = struct{}{}
	}

	return errs
}
