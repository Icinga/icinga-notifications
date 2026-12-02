package internal

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCondition(t *testing.T) {
	t.Parallel()

	t.Run("Parse", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			expr string
			want *Condition
		}{
			{name: "SingleOperand", expr: "$config.verbose$", want: &Condition{LHS: "$config.verbose$"}},
			{name: "SingleOperandTrimmed", expr: "  $config.verbose$\t", want: &Condition{LHS: "$config.verbose$"}},
			{name: "Equal", expr: "$a$ == 1", want: &Condition{LHS: "$a$", Op: EQ, RHS: "1"}},
			{name: "EqualNoSpaces", expr: "$a$==1", want: &Condition{LHS: "$a$", Op: EQ, RHS: "1"}},
			{name: "NotEqual", expr: "$a$ != 1", want: &Condition{LHS: "$a$", Op: NE, RHS: "1"}},
			{name: "Less", expr: "$a$ < 1", want: &Condition{LHS: "$a$", Op: LT, RHS: "1"}},
			{name: "LessEqual", expr: "$a$ <= 1", want: &Condition{LHS: "$a$", Op: LE, RHS: "1"}},
			{name: "Greater", expr: "$a$ > 1", want: &Condition{LHS: "$a$", Op: GT, RHS: "1"}},
			{name: "GreaterEqual", expr: "$a$ >= 1", want: &Condition{LHS: "$a$", Op: GE, RHS: "1"}},
			{name: "MacroOnBothSides", expr: "$a$ == $b$", want: &Condition{LHS: "$a$", Op: EQ, RHS: "$b$"}},
			{name: "EmptyDoubleQuotes", expr: `$a$ != ""`, want: &Condition{LHS: "$a$", Op: NE, RHS: `""`}},
			{name: "EmptySingleQuotes", expr: `$a$ != ''`, want: &Condition{LHS: "$a$", Op: NE, RHS: `''`}},
			{name: "OperatorInDoubleQuotes", expr: `$a$ == "x < y"`, want: &Condition{LHS: "$a$", Op: EQ, RHS: `"x < y"`}},
			{name: "OperatorInSingleQuotes", expr: `$a$ == 'x == y'`, want: &Condition{LHS: "$a$", Op: EQ, RHS: `'x == y'`}},
			{name: "QuotedLHS", expr: `"$a$" == x`, want: &Condition{LHS: `"$a$"`, Op: EQ, RHS: "x"}},
			{name: "OperatorInMacroName", expr: "$config.a<b$ == 1", want: &Condition{LHS: "$config.a<b$", Op: EQ, RHS: "1"}},
			{name: "ApostropheInsideOperand", expr: "don't == x", want: &Condition{LHS: "don't", Op: EQ, RHS: "x"}},
			{name: "EscapedDollar", expr: "$$5 == 5", want: &Condition{LHS: "$$5", Op: EQ, RHS: "5"}},
			{name: "TextAroundMacro", expr: "prefix-$a$ == prefix-x", want: &Condition{LHS: "prefix-$a$", Op: EQ, RHS: "prefix-x"}},
			{name: "Negation", expr: "!$a$", want: &Condition{LHS: "$a$", Negate: true}},
			{name: "NegationWithSpaces", expr: "  ! $a$ ", want: &Condition{LHS: "$a$", Negate: true}},
			{name: "NegationQuoted", expr: `!"$a$"`, want: &Condition{LHS: `"$a$"`, Negate: true}},
			{name: "NegationInsideMacroName", expr: "$config.!a$", want: &Condition{LHS: "$config.!a$"}},
			{name: "LogicalAndInQuotes", expr: `$a$ == "x && y"`, want: &Condition{LHS: "$a$", Op: EQ, RHS: `"x && y"`}},
			{name: "LogicalOrInQuotes", expr: `$a$ == 'x || y'`, want: &Condition{LHS: "$a$", Op: EQ, RHS: `'x || y'`}},
			{name: "LogicalAndInMacroName", expr: "$config.a&&b$", want: &Condition{LHS: "$config.a&&b$"}},
			{name: "SingleAmpersandAndPipe", expr: "$a$ == x&y|z", want: &Condition{LHS: "$a$", Op: EQ, RHS: "x&y|z"}},

			// Invalid test cases...
			{name: "Empty", expr: ""},
			{name: "Whitespace", expr: "   "},
			{name: "SingleEquals", expr: "$a$ = 1"},
			{name: "TripleEquals", expr: "$a$ === 1"},
			{name: "NegationWithoutOperand", expr: "!"},
			{name: "NegationWithoutOperandSpaces", expr: " !  "},
			{name: "DoubleNegation", expr: "!!$a$"},
			{name: "NegatedComparison", expr: "!$a$ == 1"},
			{name: "NegationAfterOperand", expr: "$a$ !"},
			{name: "NotEqualWithoutLHS", expr: "!= 1"},
			{name: "ChainedEqual", expr: "$a$ == 1 == 2"},
			{name: "ChainedFilter", expr: "$a$ == 1 && 1 <= 2"},
			{name: "ChainedLess", expr: "1 < $a$ < 3"},
			{name: "LogicalAnd", expr: "$a$ && $b$"},
			{name: "LogicalOr", expr: "$a$ || $b$"},
			{name: "LogicalAndNoSpaces", expr: "$a$&&$b$"},
			{name: "LogicalAndAfterComparison", expr: "$a$ == 1 && $b$"},
			{name: "LogicalOrAfterComparison", expr: "$a$ == 1 || $b$"},
			{name: "LogicalOrAfterQuote", expr: `$a$ == "x" || $b$`},
			{name: "NegatedLogicalAnd", expr: "!$a$ && $b$"},
			{name: "AngleBrackets", expr: "$a$ <> 1"},
			{name: "MissingRHS", expr: "$a$ =="},
			{name: "MissingLHS", expr: "== 1"},
			{name: "UnclosedMacro", expr: "$a == 1"},
			{name: "UnclosedDoubleQuote", expr: `$a$ == "x`},
			{name: "UnclosedSingleQuote", expr: `$a$ == 'x`},
			{name: "TextAfterQuote", expr: `$a$ == "x"y`},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				got, err := ParseCondition(tt.expr)
				if tt.want != nil {
					require.NoError(t, err)
					assert.Equal(t, *tt.want, *got)
				} else {
					require.Error(t, err)
					assert.Nil(t, got)
				}
			})
		}
	})

	t.Run("Evaluate", func(t *testing.T) {
		t.Parallel()

		r := newTestResolver(t, map[string]any{
			"verbose": true,
			"quiet":   false,
			"retries": float64(3),
			"ratio":   float64(1.5),
			"zero":    float64(0),
			"port":    8080,
			"mode":    "",
			"name":    "ops",
			"text":    "a == b",
			"unset":   nil, // unset optional options, see ChannelWrapper.SetConfig.
			"other":   nil,
		})

		tests := []struct {
			name string
			expr string
			want bool
			fail bool
		}{
			// Truthiness of a single operand.
			{name: "TruthyBool", expr: "$config.verbose$", want: true},
			{name: "FalsyBool", expr: "$config.quiet$", want: false},
			{name: "FalsyEmptyString", expr: "$config.mode$", want: false},
			{name: "FalsyUnsetOption", expr: "$config.unset$", want: false},
			{name: "FalsyOmittedOptional", expr: "$incident.muted_reason$", want: false},
			{name: "FalsyZero", expr: "$config.zero$", want: false},
			{name: "TruthyNumber", expr: "$config.retries$", want: true},
			{name: "TruthyString", expr: "$config.name$", want: true},
			{name: "FalsyOmittedTime", expr: "$incident.recovered_at$", want: false},
			{name: "FalsyMissingTag", expr: "$object.tags.service$", want: false},
			{name: "FalsyPayloadBool", expr: "$incident.muted$", want: false},
			{name: "TruthyTime", expr: "$incident.started_at$", want: true},
			{name: "FalsyLiteralCaseInsensitive", expr: "FALSE", want: false},
			{name: "FalsyZeroFloat", expr: "0.0", want: false},
			{name: "TruthyNo", expr: "no", want: true},

			// Negated truthiness.
			{name: "NegatedFalsyBool", expr: "!$config.quiet$", want: true},
			{name: "NegatedTruthyBool", expr: "!$config.verbose$", want: false},
			{name: "NegatedUnsetOption", expr: "!$config.unset$", want: true},
			{name: "NegatedOmittedOptional", expr: "!$incident.managed_by$", want: true},
			{name: "NegatedZero", expr: "!$config.zero$", want: true},
			{name: "NegatedPayloadBool", expr: "!$incident.muted$", want: true},
			{name: "NegatedEmptyQuoted", expr: `!""`, want: true},

			// Numeric comparisons.
			{name: "NumericEqual", expr: "$config.retries$ == 3", want: true},
			{name: "NumericEqualDifferentFormat", expr: "$config.retries$ == 3.0", want: true},
			{name: "NumericNotEqual", expr: "$config.retries$ != 3", want: false},
			{name: "NumericGreater", expr: "$config.port$ > 1024", want: true},
			{name: "NumericLessEqualFalse", expr: "$config.port$ <= 80", want: false},
			{name: "NumericGreaterEqualBoundary", expr: "$config.retries$ >= 3", want: true},
			{name: "NumericLessBoundary", expr: "$config.retries$ < 3", want: false},
			{name: "NumericFloat", expr: "$config.ratio$ > 1", want: true},
			{name: "NumericBothMacros", expr: "$config.retries$ < $config.port$", want: true},

			// String comparisons.
			{name: "StringEqual", expr: "$incident.severity$ == critical", want: true},
			{name: "StringEqualQuoted", expr: `$incident.severity$ == "critical"`, want: true},
			{name: "StringNotEqualSingleQuoted", expr: `$incident.severity$ != 'ok'`, want: true},
			{name: "StringEqualCaseSensitive", expr: "$incident.severity$ == CRITICAL", want: false},
			{name: "StringFromArray", expr: "$contact.addresses.0.type$ == email", want: true},
			{name: "BoolAsString", expr: "$config.verbose$ == true", want: true},
			{name: "SameMacro", expr: "$config.name$ == $config.name$", want: true},
			{name: "QuotedMacro", expr: `"$incident.severity$" == critical`, want: true},
			{name: "EscapedDollar", expr: `"$$" == $$`, want: true},

			// Empty and unset (null) values.
			{name: "EmptyEqualsEmpty", expr: `$config.mode$ == ""`, want: true},
			{name: "UnsetEqualsEmpty", expr: `$config.unset$ == ''`, want: true},
			{name: "UnsetNotEmpty", expr: `$config.unset$ != ""`, want: false},
			{name: "UnsetLess", expr: "$config.unset$ < 3", want: false},
			{name: "UnsetLessEqual", expr: "$config.unset$ <= 3", want: false},
			{name: "UnsetGreater", expr: "$config.unset$ > 3", want: false},
			{name: "UnsetGreaterEqual", expr: "$config.unset$ >= 3", want: false},
			{name: "UnsetOnRightSide", expr: "3 < $config.unset$", want: false},
			{name: "EmptyLess", expr: "$config.mode$ < 3", want: false},
			{name: "EmptyQuotedOrdering", expr: `"" >= 0`, want: false},
			{name: "BothUnsetOrdering", expr: "$config.unset$ <= $config.other$", want: false},
			{name: "OmittedOptionalEqualsEmpty", expr: `$incident.managed_by$ == ""`, want: true},
			{name: "MissingTagEqualsEmpty", expr: `$object.tags.service$ == ""`, want: true},

			// Resolved values must not affect the structure of the condition.
			{name: "ResolvedValueWithOperator", expr: `$config.text$ == "a == b"`, want: true},

			// Error cases...
			{name: "OrderingOnString", expr: "$incident.severity$ > 1", want: false, fail: true},
			{name: "OrderingOnTwoStrings", expr: "$config.name$ < zzz", want: false, fail: true},
			{name: "ObjectReference", expr: "$contact$ == x", want: false, fail: true},

			// Typos in field names must be reported, not silently evaluated as empty.
			{name: "UnknownFieldTruthiness", expr: "$config.missing$", want: false, fail: true},
			{name: "UnknownFieldNegated", expr: "!$config.missing$", want: false, fail: true},
			{name: "UnknownFieldLHS", expr: `$config.missing$ == ""`, want: false, fail: true},
			{name: "UnknownFieldRHS", expr: "3 < $config.missing$", want: false, fail: true},
			{name: "UnknownPayloadField", expr: "$incident.severty$ == critical", want: false, fail: true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				cond, err := ParseCondition(tt.expr)
				require.NoError(t, err)

				got, err := cond.Evaluate(r)
				if tt.fail {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tt.want, got)
			})
		}
	})

	t.Run("SetIf", func(t *testing.T) {
		t.Parallel()

		r := newTestResolver(t, map[string]any{"priority": float64(4)})

		load := func(setIf string) (*Command, error) {
			var cmd Command
			err := cmd.loadFromConfig([]any{
				"notify",
				map[string]any{"key": "--priority", "value": "$config.priority$", "set_if": setIf},
				"$incident.severity$",
			})
			return &cmd, err
		}

		t.Run("ConditionTrue", func(t *testing.T) {
			t.Parallel()

			cmd, err := load("$config.priority$ >= 3")
			require.NoError(t, err)

			argv, err := cmd.RenderArgs(r)
			require.NoError(t, err)
			assert.Equal(t, []string{"--priority", "4", "critical"}, argv)
		})

		t.Run("ConditionFalse", func(t *testing.T) {
			t.Parallel()

			cmd, err := load("$config.priority$ > 5")
			require.NoError(t, err)

			argv, err := cmd.RenderArgs(r)
			require.NoError(t, err)
			assert.Equal(t, []string{"critical"}, argv)
		})

		t.Run("InvalidConditionRejectedOnLoad", func(t *testing.T) {
			t.Parallel()

			_, err := load("$config.priority$ = 3")
			require.ErrorContains(t, err, "set_if")
		})

		t.Run("EvaluationErrorFailsRender", func(t *testing.T) {
			t.Parallel()

			cmd, err := load("$incident.severity$ > 3")
			require.NoError(t, err)

			_, err = cmd.RenderArgs(r)
			require.Error(t, err)
		})
	})
}
