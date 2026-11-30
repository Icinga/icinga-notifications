package internal

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testPayload is a version 1 payload as sent by Icinga Notifications, see plugin.PayloadV1.
//
// Like the real one, it omits the empty optional fields, e.g. incident.managed_by and event.type.
const testPayload = `{
	"contact": {
		"full_name": "Jane Doe",
		"addresses": [
			{"type": "email", "address": "jane@example.com"},
			{"type": "webhook", "address": "https://hooks.example.com"}
		]
	},
	"object": {
		"name": "web-01",
		"url": "https://icinga.example.com/icingadb/host?name=web-01",
		"sources": ["icinga2-master"],
		"tags": {"host": "web-01"}
	},
	"incident": {
		"severity": "critical",
		"muted": false,
		"recovered": false,
		"message": "PING CRITICAL - Packet loss = 100%",
		"summary": "PING CRITICAL",
		"started_at": "2026-11-27T10:40:00Z",
		"managed": false,
		"opened_by_source": "icinga2-master"
	},
	"event": {
		"time": "2026-11-27T10:47:30.332409+01:00",
		"summary": "PING CRITICAL",
		"message": "PING CRITICAL - Packet loss = 100%"
	},
	"summary": "Disk / is almost full",
	"body": "Line 1\nLine 2",
	"state": {"state_key": "bb7364a5-8f24-4b6a-a2d8-4658f42cd5cd", "value": "ticket-123"}
}`

// testPayloadWithoutIncident is a payload of a notification that doesn't relate to an incident.
const testPayloadWithoutIncident = `{
	"contact": {"full_name": "Jane Doe", "addresses": []},
	"object": {"name": "web-01", "url": "", "sources": [], "tags": {"host": "web-01"}},
	"incident": null,
	"event": {"type": "downtime_start", "time": "2026-11-27T10:47:30Z", "summary": "", "message": "Maintenance"},
	"summary": "Downtime started",
	"body": "Downtime started"
}`

func TestResolver(t *testing.T) {
	t.Parallel()

	t.Run("NewResolver", func(t *testing.T) {
		t.Parallel()

		t.Run("NonObjectPayload", func(t *testing.T) {
			t.Parallel()

			_, err := NewResolver(strings.NewReader(`["contact"]`), nil)
			require.Error(t, err)
		})

		t.Run("NullPayload", func(t *testing.T) {
			t.Parallel()

			_, err := NewResolver(strings.NewReader(`null`), map[string]any{"url": "https://example.com"})
			require.ErrorContains(t, err, "got null")
		})

		t.Run("NilConfig", func(t *testing.T) {
			t.Parallel()

			r := newTestResolver(t, nil)
			_, err := r.ResolveMacros("$config.url$")
			require.ErrorIs(t, err, ErrUnknownMacro)

			v, err := r.ResolveMacros("$summary$")
			require.NoError(t, err)
			assert.Equal(t, "Disk / is almost full", v)
		})
	})

	t.Run("ResolveMacros", func(t *testing.T) {
		t.Parallel()

		cfg := map[string]any{
			"url":     "https://chat.example.com",
			"channel": "#ops",
			"verbose": true,
			"retries": float64(3),
			"port":    8080,
			"macro":   "$config.url$", // resolved values must not be expanded again.
			"unset":   nil,            // unset optional options, see ChannelWrapper.SetConfig.
		}

		tests := []struct {
			name    string
			input   string
			want    string
			fail    bool
			unknown bool // whether the error must wrap ErrUnknownMacro
		}{
			{name: "Empty", input: "", want: ""},
			{name: "NoMacros", input: "plain text", want: "plain text"},
			{name: "WholeMacro", input: "$contact.full_name$", want: "Jane Doe"},
			{name: "SurroundingText", input: "Hello $contact.full_name$!", want: "Hello Jane Doe!"},
			{name: "MultipleMacros", input: "$incident.severity$: $summary$ ($contact.full_name$)", want: "critical: Disk / is almost full (Jane Doe)"},
			{name: "AdjacentMacros", input: "$contact.full_name$$incident.severity$", want: "Jane Doecritical"},
			{name: "SameMacroTwice", input: "$incident.severity$/$incident.severity$", want: "critical/critical"},
			{name: "ArrayIndex", input: "$contact.addresses.0.address$ - $contact.addresses.1.type$", want: "jane@example.com - webhook"},
			{name: "StringArray", input: "$object.sources.0$", want: "icinga2-master"},
			{name: "PayloadBool", input: "$incident.muted$", want: "false"},
			{name: "Severity", input: "$incident.severity$", want: "critical"},

			// Times are formatted according to RFC 3339, keeping their time zone but not their fractional seconds.
			{name: "Time", input: "$incident.started_at$", want: "2026-11-27T10:40:00Z"},
			{name: "TimeWithOffset", input: "$event.time$", want: "2026-11-27T10:47:30+01:00"},

			// Optional fields omitted from the JSON resolve to empty strings, just like unset ones.
			{name: "OmittedString", input: "[$incident.managed_by$]", want: "[]"},
			{name: "OmittedMutedReason", input: "[$incident.muted_reason$]", want: "[]"},
			{name: "OmittedTime", input: "[$incident.recovered_at$]", want: "[]"},
			{name: "OmittedEventType", input: "[$event.type$]", want: "[]"},

			// Data-dependent keys and indexes resolve to empty strings if missing.
			{name: "Tag", input: "$object.tags.host$", want: "web-01"},
			{name: "MissingTag", input: "[$object.tags.service$]", want: "[]"},
			{name: "IndexOutOfRange", input: "[$contact.addresses.2.address$]", want: "[]"},

			{name: "DescendIntoNullConfig", input: "[$config.unset.name$]", want: "[]"},
			{name: "ConfigUnset", input: "[$config.unset$]", want: "[]"},
			{name: "ConfigString", input: "$config.url$/$config.channel$", want: "https://chat.example.com/#ops"},
			{name: "ConfigBool", input: "$config.verbose$", want: "true"},
			{name: "ConfigFloat64", input: "$config.retries$", want: "3"},
			{name: "ConfigInt", input: "$config.port$", want: "8080"},
			{name: "ResolvedValueNotReexpanded", input: "$config.macro$", want: "$config.url$"},
			{name: "EscapedDollar", input: "costs $$5", want: "costs $5"},
			{name: "OnlyEscapedDollar", input: "$$", want: "$"},
			{name: "TwoEscapedDollars", input: "$$$$", want: "$$"},
			{name: "EscapedDollarBeforeMacro", input: "$$$config.port$", want: "$8080"},
			{name: "EscapedDollarAfterMacro", input: "$config.port$$$", want: "8080$"},

			// Invalid cases...
			{name: "UnclosedMacro", input: "$config.url", fail: true, unknown: false},
			{name: "UnclosedAfterValidMacro", input: "$summary$ and $config.url", fail: true, unknown: false},
			{name: "SingleDollar", input: "$", fail: true, unknown: false},
			{name: "UnknownTopLevel", input: "$nope$", fail: true, unknown: true},
			{name: "UnknownNested", input: "$contact.nickname$", fail: true, unknown: true},
			{name: "UnknownConfigOption", input: "$config.missing$", fail: true, unknown: true},
			{name: "GoFieldName", input: "$incident.IsMuted$", fail: true, unknown: true},
			{name: "EmptySegment", input: "$config.$", fail: true, unknown: true},
			{name: "LeadingDot", input: "$.summary$", fail: true, unknown: true},
			{name: "TrailingDot", input: "$summary.$", fail: true, unknown: true},
			{name: "NegativeIndex", input: "$contact.addresses.-1.address$", fail: true, unknown: true},
			{name: "NonNumericIndex", input: "$contact.addresses.first.address$", fail: true, unknown: true},
			{name: "UnknownFieldBelowOutOfRange", input: "$contact.addresses.5.nope$", fail: true, unknown: true},
			{name: "DescendIntoString", input: "$summary.length$", fail: true, unknown: true},
			{name: "DescendIntoTag", input: "$object.tags.host.name$", fail: true, unknown: true},
			{name: "DescendIntoTime", input: "$incident.started_at.year$", fail: true, unknown: true},
			{name: "DescendIntoSeverity", input: "$incident.severity.name$", fail: true, unknown: true},

			// The channel state is not exposed to channel files.
			{name: "State", input: "$state$", fail: true, unknown: true},
			{name: "StateValue", input: "$state.value$", fail: true, unknown: true},
			{name: "StateKey", input: "$state.state_key$", fail: true, unknown: true},

			{name: "ObjectReference", input: "$contact$", fail: true, unknown: false},
			{name: "ArrayReference", input: "$contact.addresses$", fail: true, unknown: false},
			{name: "MapReference", input: "$object.tags$", fail: true, unknown: false},
			{name: "ConfigReference", input: "$config$", fail: true, unknown: false},
		}

		r := newTestResolver(t, cfg)
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				got, err := r.ResolveMacros(tt.input)
				if tt.fail {
					require.Error(t, err)
					assert.Empty(t, got)
					if tt.unknown {
						assert.ErrorIs(t, err, ErrUnknownMacro)
					} else {
						assert.NotErrorIs(t, err, ErrUnknownMacro)
					}
				} else {
					require.NoError(t, err)
					assert.Equal(t, tt.want, got)
				}
			})
		}
	})

	t.Run("ResolveMacrosWithoutIncident", func(t *testing.T) {
		t.Parallel()

		r, err := NewResolver(strings.NewReader(testPayloadWithoutIncident), nil)
		require.NoError(t, err)

		tests := []struct {
			name  string
			input string
			want  string
			fail  bool
		}{
			// All incident fields resolve to empty strings, regardless of their type.
			{name: "String", input: "[$incident.summary$]", want: "[]"},
			{name: "Bool", input: "[$incident.muted$]", want: "[]"},
			{name: "Time", input: "[$incident.started_at$]", want: "[]"},
			{name: "Severity", input: "[$incident.severity$]", want: "[]"},
			{name: "EventType", input: "$event.type$", want: "downtime_start"},
			{name: "NoAddress", input: "[$contact.addresses.0.address$]", want: "[]"},

			// The path is checked against the type even if the incident is null.
			{name: "Time", input: "[$incident.severty$]", fail: true},
			{name: "Time", input: "[$incident.musted$]", fail: true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				got, err := r.ResolveMacros(tt.input)
				if tt.fail {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tt.want, got)
			})
		}
	})
}

func TestHasUnclosedMacro(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "Empty", input: "", want: false},
		{name: "NoMacros", input: "plain text", want: false},
		{name: "ClosedMacro", input: "$config.url$", want: false},
		{name: "MultipleMacros", input: "$a$ and $b$", want: false},
		{name: "EscapedDollar", input: "costs $$5", want: false},
		{name: "Unclosed", input: "$config.url", want: true},
		{name: "SingleDollar", input: "$", want: true},
		{name: "OddDollars", input: "$a$ $b", want: true},
		{name: "ThreeConsecutiveDollars", input: "$$$", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, hasUnclosedMacro(tt.input))
		})
	}
}

func newTestResolver(t *testing.T, cfg map[string]any) *Resolver {
	r, err := NewResolver(strings.NewReader(testPayload), cfg)
	require.NoError(t, err)
	return r
}
