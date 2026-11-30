package internal

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/icinga/icinga-go-library/config"
	"github.com/icinga/icinga-go-library/notifications/plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestYAMLFile(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		newFile := func(options ...plugin.ConfigOption) *YAMLFile {
			return &YAMLFile{Config: options, RawCommand: []any{"notify"}}
		}

		t.Run("Valid", func(t *testing.T) {
			t.Parallel()

			yf := newFile(plugin.ConfigOption{
				ConfigOptionCommon: testOption("mode", "option"),
				Children:           []plugin.ChildOption{{ConfigOptionCommon: testOption("endpoint", "string")}},
			})
			require.NoError(t, yf.Validate())
			assert.Equal(t, map[string]struct{}{"mode": {}, "endpoint": {}}, yf.optionNames)
		})

		t.Run("MissingLabel", func(t *testing.T) {
			t.Parallel()

			yf := newFile(plugin.ConfigOption{Name: "url", Type: "string"})
			require.ErrorContains(t, yf.Validate(), "config[0]: label must not be empty")
		})

		t.Run("MissingChildLabel", func(t *testing.T) {
			t.Parallel()

			yf := newFile(plugin.ConfigOption{
				ConfigOptionCommon: testOption("mode", "option"),
				Children:           []plugin.ChildOption{{Name: "endpoint"}},
			})
			require.ErrorContains(t, yf.Validate(), "config[0].children[0]: label must not be empty")
		})

		t.Run("DuplicateNameAcrossParentAndChild", func(t *testing.T) {
			t.Parallel()

			yf := newFile(
				plugin.ConfigOption{ConfigOptionCommon: testOption("endpoint", "string")},
				plugin.ConfigOption{
					ConfigOptionCommon: testOption("mode", "option"),
					Children:           []plugin.ChildOption{{ConfigOptionCommon: testOption("endpoint", "string")}},
				},
			)
			require.ErrorContains(t, yf.Validate(), `config[1].children[0]: duplicate name "endpoint"`)
		})

		t.Run("DuplicateAfterEarlierError", func(t *testing.T) {
			t.Parallel()

			// An invalid option must not prevent duplicates of later options from being reported.
			yf := newFile(
				plugin.ConfigOption{Name: "url"},
				plugin.ConfigOption{ConfigOptionCommon: testOption("token", "secret")},
				plugin.ConfigOption{ConfigOptionCommon: testOption("token", "secret")},
			)
			require.ErrorContains(t, yf.Validate(), `config[2]: duplicate name "token"`)
		})

		t.Run("InvalidNames", func(t *testing.T) {
			t.Parallel()

			// Names that can't be referenced as $config.<name>$ must be rejected.
			for _, name := range []string{"a.b", "a$b", "a b", "ä", "a/b"} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					yf := newFile(plugin.ConfigOption{ConfigOptionCommon: testOption(name, "string")})
					require.ErrorContains(t, yf.Validate(), "config[0]: invalid name")
				})
			}
		})

		t.Run("InvalidChildName", func(t *testing.T) {
			t.Parallel()

			yf := newFile(plugin.ConfigOption{
				ConfigOptionCommon: testOption("mode", "option"),
				Children:           []plugin.ChildOption{{ConfigOptionCommon: testOption("end.point", "string")}},
			})
			require.ErrorContains(t, yf.Validate(), "config[0].children[0]: invalid name")
		})

		t.Run("ValidNames", func(t *testing.T) {
			t.Parallel()

			yf := newFile(
				plugin.ConfigOption{ConfigOptionCommon: testOption("webhook_url", "string")},
				plugin.ConfigOption{ConfigOptionCommon: testOption("api-token", "secret")},
				plugin.ConfigOption{ConfigOptionCommon: testOption("Retries2", "number")},
			)
			require.NoError(t, yf.Validate())
		})

		t.Run("RepeatedValidateDoesNotDuplicateArgs", func(t *testing.T) {
			t.Parallel()

			yf := &YAMLFile{RawCommand: []any{"notify", "--verbose"}}
			require.NoError(t, yf.Validate())
			require.NoError(t, yf.Validate())
			assert.Len(t, yf.Command.args, 1)
		})
	})

	// The tests above construct YAMLFile values directly, so these ensure that a real channel file is decoded as
	// documented, e.g. that the YAML keys map to the right fields and that the shebang line is just a comment.
	t.Run("FromYAMLFile", func(t *testing.T) {
		t.Parallel()

		load := func(t *testing.T, content string) (*YAMLFile, error) {
			path := filepath.Join(t.TempDir(), "x_test")
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

			var yf YAMLFile
			return &yf, config.FromYAMLFile(path, &yf)
		}

		t.Run("Valid", func(t *testing.T) {
			t.Parallel()

			yf, err := load(t, `#!/usr/libexec/icinga-notifications/channel-wrapper
config:
  - name: url
    type: string
    label:
      en_US: URL
    required: true
  - name: priority
    type: number
    label:
      en_US: Priority

environment:
  API_TOKEN: $config.url$

command:
  - /usr/bin/curl
  - --silent
  - key: --header
    value: "X-Severity: $incident.severity$"
  - key: --data-urlencode
    value: priority=$config.priority$
    set_if: $config.priority$ >= 3
  - key: --fail
    set_if: "!$incident.muted$"
  - --
  - $config.url$
`)
			require.NoError(t, err)

			require.Len(t, yf.Config, 2)
			assert.Equal(t, "url", yf.Config[0].Name)
			assert.True(t, yf.Config[0].Required)
			assert.True(t, yf.HasOption("priority"))
			assert.Equal(t, Environment{"API_TOKEN": "$config.url$"}, yf.Env) //#nosec G101
			assert.Equal(t, "/usr/bin/curl", yf.Command.Path)

			r := newTestResolver(t, map[string]any{"url": "https://example.com", "priority": nil})
			argv, err := yf.Command.RenderArgs(r)
			require.NoError(t, err)
			assert.Equal(t, []string{"--silent", "--header", "X-Severity: critical", "--fail", "--", "https://example.com"}, argv)

			r = newTestResolver(t, map[string]any{"url": "https://example.com", "priority": 4})
			argv, err = yf.Command.RenderArgs(r)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"--silent", "--header", "X-Severity: critical", "--data-urlencode", "priority=4", "--fail", "--", "https://example.com",
			}, argv)
		})

		t.Run("ValidationErrorsAreReported", func(t *testing.T) {
			t.Parallel()

			_, err := load(t, `config:
  - name: a.b
    type: string
    label:
      en_US: A
environment:
  1INVALID: x
command: []
`)
			require.Error(t, err)
			assert.ErrorContains(t, err, `config[0]: invalid name "a.b"`)
			assert.ErrorContains(t, err, "invalid environment variable names: 1INVALID")
			assert.ErrorContains(t, err, "command must not be empty")
		})

		t.Run("MissingCommand", func(t *testing.T) {
			t.Parallel()

			_, err := load(t, "config: []\n")
			require.ErrorContains(t, err, "command must not be empty")
		})
	})
}

// testOption returns a config option with the given name and type and a label, as required by [YAMLFile.Validate].
func testOption(name, typ string) plugin.ConfigOptionCommon {
	return plugin.ConfigOptionCommon{Name: name, Type: typ, Label: map[string]string{"en_US": name}}
}
