package internal

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommand(t *testing.T) {
	t.Parallel()

	r := newTestResolver(t, map[string]any{"url": "https://chat.example.com"})

	t.Run("LoadFromConfig", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name   string
			config []any
			path   string
			argv   []string
			fail   bool
		}{
			{name: "PathOnly", config: []any{"notify"}, path: "notify", argv: nil},
			{
				name:   "PlainStrings",
				config: []any{"curl", "-X", "POST", "$config.url$"},
				path:   "curl",
				argv:   []string{"-X", "POST", "https://chat.example.com"},
			},
			{name: "DashValueStaysPositional", config: []any{"cmd", "-", "-5"}, path: "cmd", argv: []string{"-", "-5"}},
			{name: "Scalars", config: []any{"cmd", 5, true, 1.5, uint64(7)}, path: "cmd", argv: []string{"5", "true", "1.5", "7"}},
			{name: "KeyOnly", config: []any{"cmd", map[string]any{"key": "--verbose"}}, path: "cmd", argv: []string{"--verbose"}},
			{name: "ValueOnly", config: []any{"cmd", map[string]any{"value": "$incident.severity$"}}, path: "cmd", argv: []string{"critical"}},
			{
				name:   "KeyAndValue",
				config: []any{"cmd", map[string]any{"key": "--url", "value": "$config.url$"}, "tail"},
				path:   "cmd",
				argv:   []string{"--url", "https://chat.example.com", "tail"},
			},
			{name: "NumericValue", config: []any{"cmd", map[string]any{"key": "--retries", "value": 3}}, path: "cmd", argv: []string{"--retries", "3"}},

			// Invalid config...
			{name: "Empty", config: nil, fail: true},
			{name: "NonStringPath", config: []any{5}, fail: true},
			{name: "EmptyPath", config: []any{""}, fail: true},
			{name: "NilArgument", config: []any{"cmd", nil}, fail: true},
			{name: "ListArgument", config: []any{"cmd", []any{"x"}}, fail: true},
			{name: "UnclosedMacro", config: []any{"cmd", "$config.url"}, fail: true},
			{name: "EmptyMap", config: []any{"cmd", map[string]any{}}, fail: true},
			{name: "UnknownField", config: []any{"cmd", map[string]any{"key": "--x", "valeu": "y"}}, fail: true},
			{name: "NonStringKey", config: []any{"cmd", map[string]any{"key": 5}}, fail: true},
			{name: "EmptyKey", config: []any{"cmd", map[string]any{"key": ""}}, fail: true},
			{name: "ListValue", config: []any{"cmd", map[string]any{"key": "--x", "value": []any{"y"}}}, fail: true},
			{name: "UnclosedMacroInValue", config: []any{"cmd", map[string]any{"key": "--x", "value": "$config.url"}}, fail: true},
			{name: "NonStringSetIf", config: []any{"cmd", map[string]any{"key": "--x", "set_if": true}}, fail: true},
			{name: "InvalidSetIf", config: []any{"cmd", map[string]any{"key": "--x", "set_if": "$config.url$ = 1"}}, fail: true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				var cmd Command
				if tt.fail {
					require.Error(t, cmd.loadFromConfig(tt.config))
				} else {
					require.NoError(t, cmd.loadFromConfig(tt.config))
					assert.Equal(t, tt.path, cmd.Path)

					argv, err := cmd.RenderArgs(r)
					require.NoError(t, err)
					assert.Equal(t, tt.argv, argv)
				}
			})
		}
	})
}
