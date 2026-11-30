//go:generate go tool stringer -linecomment -type Operator -output condition_string.go

package internal

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Operator is a comparison operator of a [Condition].
type Operator uint8

const (
	// OpNone is the zero value, used by conditions that only check the truthiness of a single operand.
	OpNone Operator = iota // none

	EQ // ==
	NE // !=
	LT // <
	GT // >
	LE // <=
	GE // >=
)

// Condition is a parsed `set_if` expression.
//
// It is either a single operand, which is checked for truthiness (see [isTruthy])
// and may be negated with a leading `!` (e.g. `!$config.quiet$`), or a single
// comparison of the form `<lhs> <op> <rhs>` with one of the operators ==, !=, <,
// <=, > or >=. Chained comparisons such as `$a$ < $b$ < $c$` and logical operators
// (&& and ||) outside of quotes or macros are rejected, and so is negating a
// comparison, as `!$a$ == 1` would be ambiguous.
//
// See https://icinga.com/docs/icinga-notifications/latest/doc/11-Channel-Wrapper/#conditions for details.
type Condition struct {
	LHS    string   // Left-hand side operand, or the only operand if Op is OpNone.
	Op     Operator // Comparison operator, or OpNone for a truthiness check of LHS.
	RHS    string   // Right-hand side operand, empty if Op is OpNone.
	Negate bool     // Whether the truthiness check is inverted, only valid if Op is OpNone.
}

// ParseCondition parses the given `set_if` expression into a [Condition].
//
// The expression is split into its operands before any macros are resolved, so resolved
// values containing operator characters can't change the structure of the condition.
func ParseCondition(expr string) (*Condition, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, errors.New("condition must not be empty")
	}

	var (
		inMacro       bool
		quote         byte // The currently open quote character, if any.
		operandStart  int  // Start index of the operand currently being scanned.
		opStart       = -1
		opEnd         = -1
		closedQuoteAt = -1 // Index of the most recent closing quote of the current operand.
		negate        bool // Whether the expression starts with a negating '!'.
	)

	for i := 0; i < len(expr); i++ {
		c := expr[i]

		switch {
		case quote != 0:
			if c == quote {
				quote = 0
				closedQuoteAt = i
			}
		case c == '$':
			if !inMacro && i+1 < len(expr) && expr[i+1] == '$' {
				i++ // Skip escaped dollar sign.
				continue
			}
			inMacro = !inMacro
		case inMacro:
			// Everything inside a macro is part of the macro name.
		case (c == '"' || c == '\'') && strings.TrimSpace(expr[operandStart:i]) == "":
			// Quotes are only special at the beginning of an operand, so "don't" works without quoting.
			quote = c
		case c == '!' && !negate && opStart == -1 && strings.TrimSpace(expr[:i]) == "" &&
			(i+1 == len(expr) || expr[i+1] != '='):
			// A leading '!' (but not "!=") negates the expression. The operand starts after it.
			negate = true
			operandStart = i + 1
		case c == '=' || c == '!' || c == '<' || c == '>':
			n := 1
			if i+1 < len(expr) && expr[i+1] == '=' {
				n = 2
			}

			op := expr[i : i+n]
			if op == "=" || op == "!" {
				return nil, fmt.Errorf("invalid operator %q in condition %q (did you mean \"==\" or \"!=\"?)", op, expr)
			}
			if opStart != -1 {
				return nil, fmt.Errorf("chained comparisons are not supported: %q", expr)
			}

			opStart, opEnd = i, i+n
			operandStart = opEnd
			closedQuoteAt = -1
			i += n - 1
		case (c == '&' || c == '|') && i+1 < len(expr) && expr[i+1] == c:
			// Without this, "$a$ && $b$" would be accepted as a single (always truthy) operand,
			// and "$a$ == 1 && $b$" would silently compare $a$ against the string "1 && $b$".
			return nil, fmt.Errorf("logical operator %q is not supported in condition %q", expr[i:i+2], expr)
		default:
			if closedQuoteAt != -1 && c != ' ' && c != '\t' {
				return nil, fmt.Errorf("unexpected text after closing quote in condition %q", expr)
			}
		}
	}

	if inMacro {
		return nil, fmt.Errorf("missing closing '$' in condition %q", expr)
	}
	if quote != 0 {
		return nil, fmt.Errorf("missing closing %c in condition %q", quote, expr)
	}

	if negate && opStart != -1 {
		return nil, fmt.Errorf("negating a comparison is not supported, use the opposite comparison instead: %q", expr)
	}

	if opStart == -1 {
		if !negate {
			return &Condition{LHS: strings.TrimSpace(expr)}, nil
		}

		lhs := strings.TrimSpace(expr[operandStart:])
		if lhs == "" {
			return nil, fmt.Errorf("'!' requires an operand in condition %q", expr)
		}

		return &Condition{LHS: lhs, Negate: true}, nil
	}

	op, err := parseOp(expr[opStart:opEnd])
	if err != nil {
		return nil, err
	}

	cond := &Condition{LHS: strings.TrimSpace(expr[:opStart]), Op: op, RHS: strings.TrimSpace(expr[opEnd:])}
	if cond.LHS == "" || cond.RHS == "" {
		return nil, fmt.Errorf("operator %q requires an operand on both sides in condition %q", cond.Op, expr)
	}

	return cond, nil
}

// Evaluate resolves the operands of the condition using the given resolver and evaluates it.
func (c *Condition) Evaluate(r *Resolver) (bool, error) {
	lhs, err := resolveOperand(r, c.LHS)
	if err != nil {
		return false, err
	}

	if c.Op == OpNone {
		return isTruthy(lhs) != c.Negate, nil
	}

	rhs, err := resolveOperand(r, c.RHS)
	if err != nil {
		return false, err
	}

	lnum, lerr := strconv.ParseFloat(lhs, 64)
	rnum, rerr := strconv.ParseFloat(rhs, 64)

	var res int
	if lerr == nil && rerr == nil {
		res = cmp.Compare(lnum, rnum)
	} else if c.Op == EQ || c.Op == NE {
		res = cmp.Compare(lhs, rhs)
	} else {
		if lhs == "" || rhs == "" {
			// A missing value (e.g. an unset optional config option) is neither smaller nor greater than
			// anything, so the argument guarded by the condition is skipped regardless of the operator.
			return false, nil
		}

		// Lexicographic ordering is rarely what's intended (e.g. "critical" > "1" would be true), so refuse it.
		return false, fmt.Errorf("operator %q requires numeric operands, got %q and %q", c.Op, lhs, rhs)
	}

	switch c.Op {
	case EQ:
		return res == 0, nil
	case NE:
		return res != 0, nil
	case LT:
		return res < 0, nil
	case LE:
		return res <= 0, nil
	case GT:
		return res > 0, nil
	case GE:
		return res >= 0, nil
	default:
		return false, fmt.Errorf("unsupported operator %q", c.Op)
	}
}

// resolveOperand strips optional surrounding quotes from the operand and resolves its macros.
func resolveOperand(r *Resolver, operand string) (string, error) {
	if len(operand) >= 2 && (operand[0] == '"' || operand[0] == '\'') && operand[len(operand)-1] == operand[0] {
		operand = operand[1 : len(operand)-1]
	}

	return r.ResolveMacros(operand)
}

// isTruthy reports whether the resolved value of a single-operand condition counts as true.
//
// Empty strings, "false" (case-insensitive) and numeric zero values are false, everything else is true.
func isTruthy(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "false") {
		return false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f != 0
	}

	return true
}

// parseOp parses the given comparison operator, e.g. "<=", into an [Operator].
func parseOp(s string) (Operator, error) {
	switch s {
	case "==":
		return EQ, nil
	case "!=":
		return NE, nil
	case "<":
		return LT, nil
	case ">":
		return GT, nil
	case "<=":
		return LE, nil
	case ">=":
		return GE, nil
	default:
		return OpNone, fmt.Errorf("unsupported operator %q", s)
	}
}
