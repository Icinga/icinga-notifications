package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/icinga/icinga-go-library/notifications/plugin"
	"github.com/icinga/icinga-notifications/cmd/channel-wrapper/internal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPayload = `{}`

func TestChannelWrapper(t *testing.T) {
	t.Parallel()

	t.Run("UnmarshalJSON", func(t *testing.T) {
		t.Parallel()

		// SetConfig calls UnmarshalJSON twice on the same instance: first via plugin.PopulateDefaults with the
		// defaults, then with the actual config. The second call must not drop defaults that it doesn't override.
		var ch ChannelWrapper
		require.NoError(t, ch.UnmarshalJSON([]byte(`{"url": "https://default.example.com", "priority": 3}`)))
		require.NoError(t, ch.UnmarshalJSON([]byte(`{"url": "https://chat.example.com", "token": "secret"}`)))
		require.NoError(t, ch.UnmarshalJSON([]byte(`null`)))

		assert.Equal(t, map[string]any{
			"url":      "https://chat.example.com",
			"priority": json.Number("3"),
			"token":    "secret",
		}, ch.Config)

		require.Error(t, ch.UnmarshalJSON([]byte(`["url"]`)))
	})

	t.Run("UnmarshalJSONKeepsLargeIntegers", func(t *testing.T) {
		t.Parallel()

		// 2^63+1 can't be represented as float64, so it would be rounded without json.Number.
		var ch ChannelWrapper
		require.NoError(t, ch.UnmarshalJSON([]byte(`{"id": 9223372036854775809}`)))

		r, err := internal.NewResolver(strings.NewReader(testPayload), ch.Config)
		require.NoError(t, err)

		v, err := r.ResolveMacros("$config.id$")
		require.NoError(t, err)
		assert.Equal(t, "9223372036854775809", v)
	})

	t.Run("SetConfig", func(t *testing.T) {
		t.Parallel()

		t.Run("UnsetOptionalOptionsResolveToEmpty", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			require.NoError(t, ch.SetConfig([]byte(`{"url": "https://chat.example.com"}`)))

			r, err := internal.NewResolver(strings.NewReader(testPayload), ch.Config)
			require.NoError(t, err)

			v, err := r.ResolveMacros("[$config.token$][$config.priority$]")
			require.NoError(t, err)
			assert.Equal(t, "[][]", v)

			env, err := ch.file.Env.Render(r)
			require.NoError(t, err)
			assert.Equal(t, []string{"API_TOKEN="}, env)

			_, err = r.ResolveMacros("$config.tokn$")
			require.ErrorIs(t, err, internal.ErrUnknownMacro, "typos in option names must still be reported")
		})

		t.Run("SetOptionalOptionsAreKept", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			require.NoError(t, ch.SetConfig([]byte(`{"url": "https://chat.example.com", "token": "secret"}`)))
			assert.Equal(t, "secret", ch.Config["token"])
		})

		t.Run("MissingRequiredOption", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			err := ch.SetConfig([]byte(`{"token": "secret"}`))
			require.ErrorContains(t, err, "url")
			assert.Nil(t, ch.Config, "config must not be applied on error")
		})

		t.Run("RequiredOptionNull", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			require.ErrorContains(t, ch.SetConfig([]byte(`{"url": null}`)), "url")
		})

		t.Run("RequiredOptionEmptyString", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			require.ErrorContains(t, ch.SetConfig([]byte(`{"url": ""}`)), "url")
		})

		t.Run("RequiredChildEmptyString", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			err := ch.SetConfig([]byte(`{"url": "https://chat.example.com", "mode": "custom", "endpoint": ""}`))
			require.ErrorContains(t, err, "endpoint")
		})

		t.Run("NullConfig", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			require.NotPanics(t, func() {
				require.ErrorContains(t, ch.SetConfig([]byte(`null`)), "url")
			})
		})

		t.Run("UnknownOption", func(t *testing.T) {
			t.Parallel()

			ch := newTestChannelWrapper(t)
			err := ch.SetConfig([]byte(`{"url": "https://chat.example.com", "colour": "red"}`))
			require.ErrorContains(t, err, "colour")
		})

		t.Run("ChildOptions", func(t *testing.T) {
			t.Parallel()

			t.Run("DefaultsAndInactiveRequiredChild", func(t *testing.T) {
				t.Parallel()

				ch := newTestChannelWrapper(t)
				require.NoError(t, ch.SetConfig([]byte(`{"url": "https://chat.example.com"}`)))
				assert.Equal(t, "json", ch.Config["format"])
				assert.Contains(t, ch.Config, "endpoint", "unset children must be known to the resolver")
				assert.Nil(t, ch.Config["endpoint"])
			})

			t.Run("SetChildIsKept", func(t *testing.T) {
				t.Parallel()

				ch := newTestChannelWrapper(t)
				require.NoError(t, ch.SetConfig([]byte(`{"url": "https://chat.example.com", "format": "xml"}`)))
				assert.Equal(t, "xml", ch.Config["format"])
			})

			t.Run("RequiredChildOfOtherParentValue", func(t *testing.T) {
				t.Parallel()

				ch := newTestChannelWrapper(t)
				require.NoError(t, ch.SetConfig([]byte(`{"url": "https://chat.example.com", "mode": "default"}`)))
			})

			t.Run("RequiredChildOfActiveParentValue", func(t *testing.T) {
				t.Parallel()

				ch := newTestChannelWrapper(t)
				err := ch.SetConfig([]byte(`{"url": "https://chat.example.com", "mode": "custom"}`))
				require.ErrorContains(t, err, "endpoint")

				require.NoError(t, ch.SetConfig(
					[]byte(`{"url": "https://chat.example.com", "mode": "custom", "endpoint": "https://example.com"}`),
				))
			})
		})
	})
}

// testOption returns a config option with the given name and type and a label, as required by [YAMLFile.Validate].
func testOption(name, typ string) plugin.ConfigOptionCommon {
	return plugin.ConfigOptionCommon{Name: name, Type: typ, Label: map[string]string{"en_US": name}}
}

func newTestChannelWrapper(t *testing.T) *ChannelWrapper {
	required := func(o plugin.ConfigOptionCommon) plugin.ConfigOptionCommon {
		o.Required = true
		return o
	}
	withDefault := func(o plugin.ConfigOptionCommon, def any) plugin.ConfigOptionCommon {
		o.Default = def
		return o
	}

	file := &internal.YAMLFile{
		Config: []plugin.ConfigOption{
			{ConfigOptionCommon: required(testOption("url", "string"))},
			{ConfigOptionCommon: testOption("token", "secret")},
			{ConfigOptionCommon: testOption("priority", "number")},
			{
				ConfigOptionCommon: testOption("mode", "option"),
				Children: []plugin.ChildOption{
					// Always shown, so its default must be accepted regardless of the parent's value.
					{ConfigOptionCommon: withDefault(testOption("format", "string"), "json")},
					// Only shown (and thus only required) if the mode is "custom".
					{ConfigOptionCommon: required(testOption("endpoint", "string")), ParentValues: []any{"custom"}},
				},
			},
		},
		Env:        internal.Environment{"API_TOKEN": "$config.token$"}, //#nosec G101
		RawCommand: []any{"notify", "$config.url$"},
	}
	require.NoError(t, file.Validate())

	// A non-nil file makes initialize() a no-op, so the YAML file from os.Args isn't needed.
	return &ChannelWrapper{Name: "test", file: file}
}
