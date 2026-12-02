package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/icinga/icinga-go-library/notifications/event"
	"github.com/icinga/icinga-go-library/notifications/plugin"
)

// ErrUnknownMacro is returned when a macro references a path that exists neither in the payload nor the channel config.
var ErrUnknownMacro = errors.New("unknown macro")

// hiddenPayloadFields lists the JSON names of top-level [plugin.PayloadV1] fields that macros can't reference.
var hiddenPayloadFields = map[string]struct{}{"state": {}}

var (
	timeType     = reflect.TypeFor[time.Time]()
	severityType = reflect.TypeFor[event.Severity]()
)

// Resolver resolves $macro$ references against the notification payload and the channel config.
//
// The payload fields are addressable at the top level by the JSON names of the [plugin.PayloadV1] fields
// (e.g. $contact.full_name$), except for [hiddenPayloadFields], and the channel config is available under
// the "config" key (e.g. $config.webhook_url$).
//
// See https://icinga.com/docs/icinga-notifications/latest/doc/11-Channel-Wrapper/#macros for details.
type Resolver struct {
	payload reflect.Value // The decoded *plugin.PayloadV1, never nil.
	config  map[string]any
}

// NewResolver creates a new [Resolver] for the given version 1 payload and channel config.
func NewResolver(r io.Reader, cfg map[string]any) (*Resolver, error) {
	var payload *plugin.PayloadV1
	if err := json.NewDecoder(r).Decode(&payload); err != nil {
		return nil, fmt.Errorf("cannot decode payload: %w", err)
	}
	if payload == nil {
		return nil, errors.New("payload must be a JSON object, got null")
	}

	return &Resolver{payload: reflect.ValueOf(payload), config: cfg}, nil
}

// ResolveMacros replaces all $macro$ references in s with their resolved values.
//
// A literal dollar sign can be written as "$$". Macros referencing a value that isn't set, e.g. a null value,
// an omitted optional payload field or a missing object tag, resolve to an empty string (see [resolveValue]).
// Returns an error if a macro is not closed, references a non-scalar value, or references an unknown path
// (wrapping [ErrUnknownMacro] in the latter case).
func (r *Resolver) ResolveMacros(s string) (string, error) {
	originalS := s
	var b strings.Builder
	for {
		start := strings.IndexByte(s, '$')
		if start == -1 {
			b.WriteString(s)
			return b.String(), nil
		}

		end := strings.IndexByte(s[start+1:], '$')
		if end == -1 {
			return "", fmt.Errorf("missing closing '$' in %q", originalS)
		}

		b.WriteString(s[:start])
		if name := s[start+1 : start+1+end]; name == "" {
			b.WriteByte('$') // "$$" escapes a literal dollar sign
		} else if v, err := r.resolve(name); err != nil {
			return "", err
		} else {
			b.WriteString(v)
		}
		s = s[start+end+2:]
	}
}

// resolve looks up the dot-separated path (e.g. "contact.addresses.0.address") and returns its string value.
func (r *Resolver) resolve(path string) (string, error) {
	parts := strings.Split(path, ".")
	if parts[0] == "config" {
		// The config options are known from the channel file and SetConfig registers all of them,
		// even unset ones, so a missing key is always a typo and must be reported.
		return resolveValue(path, reflect.ValueOf(r.config), parts[1:], true)
	}

	if _, hidden := hiddenPayloadFields[parts[0]]; hidden {
		return "", fmt.Errorf("%w %q", ErrUnknownMacro, path)
	}

	// Map keys in the payload, such as object tags, depend on the notification, so missing keys resolve to empty.
	return resolveValue(path, r.payload, parts, false)
}

// resolveValue descends into v along the given path parts and formats the value found there, see [formatValue].
//
// Struct fields are looked up by their JSON name, map values by their key and slice elements by their index.
// A null value resolves to an empty string, and so does anything below it, as well as an out-of-range slice index
// and, unless strictMaps is set, a missing map key. Below a nil pointer, an out-of-range index or a missing map key,
// the rest of the path is still checked against the type, so that typos are reported even if the value is null.
func resolveValue(path string, v reflect.Value, parts []string, strictMaps bool) (string, error) {
	var isNull bool
	for _, part := range parts {
		v, isNull = deref(v, isNull)
		if !v.IsValid() {
			// An untyped nil, e.g. an unset config option. There's no type to check the rest of the path against.
			return "", nil
		}

		switch {
		case v.Type() == timeType || v.Type() == severityType:
			return "", fmt.Errorf("%w %q: cannot descend into %s", ErrUnknownMacro, path, v.Type())
		case v.Kind() == reflect.Struct:
			field, ok := fieldByJSONName(v, part)
			if !ok {
				return "", fmt.Errorf("%w %q", ErrUnknownMacro, path)
			}
			v = field
		case v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.String:
			elem := v.MapIndex(reflect.ValueOf(part).Convert(v.Type().Key()))
			if !elem.IsValid() {
				if strictMaps {
					return "", fmt.Errorf("%w %q", ErrUnknownMacro, path)
				}
				isNull, elem = true, reflect.Zero(v.Type().Elem())
			}
			v = elem
		case v.Kind() == reflect.Slice:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 {
				return "", fmt.Errorf("%w %q: invalid index %q", ErrUnknownMacro, path, part)
			}
			if i < v.Len() {
				v = v.Index(i)
			} else {
				isNull, v = true, reflect.Zero(v.Type().Elem())
			}
		default:
			return "", fmt.Errorf("%w %q: cannot descend into %s", ErrUnknownMacro, path, v.Type())
		}
	}

	v, isNull = deref(v, isNull)
	if !v.IsValid() {
		return "", nil
	}

	return formatValue(path, v, isNull)
}

// formatValue formats the scalar value v as a string, or returns an empty string if isNull is set.
//
// Times are formatted according to RFC 3339, and severities by their name. Zero times (e.g. "recovered_at" of an
// incident that isn't recovered) and [event.SeverityNone] resolve to empty strings, as they represent unset values.
// Objects and arrays can't be formatted and result in an error, even if they are null.
func formatValue(path string, v reflect.Value, isNull bool) (string, error) {
	switch v.Type() {
	case timeType:
		if t := v.Interface().(time.Time); !isNull && !t.IsZero() { //nolint:forcetypeassert
			return t.Format(time.RFC3339), nil
		}
		return "", nil
	case severityType:
		if s := event.Severity(v.Uint()); !isNull && s != event.SeverityNone { //#nosec G115
			return s.String(), nil
		}
		return "", nil
	}

	switch v.Kind() {
	case reflect.Struct, reflect.Map:
		return "", fmt.Errorf("macro %q references an object, not a scalar value", path)
	case reflect.Slice, reflect.Array:
		return "", fmt.Errorf("macro %q references an array, not a scalar value", path)
	default:
		if isNull {
			return "", nil
		}
	}

	switch v.Kind() {
	case reflect.String: // Includes json.Number, which config numbers are decoded as.
		return v.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(v.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'g', -1, v.Type().Bits()), nil
	default:
		return "", fmt.Errorf("macro %q references a %s, not a scalar value", path, v.Type())
	}
}

// deref dereferences pointers and interfaces in v and reports whether the value is null.
//
// A nil pointer is replaced by the zero value of its element type, so that the caller can keep checking the path
// against the type. A nil interface has no element type, so it results in an invalid [reflect.Value]. The given
// isNull is returned as-is if v isn't nil, so that the null state is kept while descending below a null value.
func deref(v reflect.Value, isNull bool) (reflect.Value, bool) {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			if v.Kind() == reflect.Interface {
				return reflect.Value{}, true
			}
			return reflect.Zero(v.Type().Elem()), true
		}
		v = v.Elem()
	}

	return v, isNull
}

// fieldByJSONName returns the exported field of the struct v whose JSON name is the given name.
func fieldByJSONName(v reflect.Value, name string) (reflect.Value, bool) {
	t := v.Type()
	for field := range t.Fields() {
		if !field.IsExported() || field.Anonymous {
			continue
		}
		jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if jsonName == "" {
			jsonName = field.Name
		}
		if jsonName != "-" && jsonName == name {
			return v.FieldByName(field.Name), true
		}
	}

	return reflect.Value{}, false
}

// hasUnclosedMacro reports whether s contains a '$' without a matching closing '$'.
//
// A macro is a substring enclosed in '$' characters (e.g. $config.url$), and "$$" is an escaped dollar sign.
// This allows reporting validation errors when loading the configuration, rather than for every notification
// in [Resolver.ResolveMacros]. It returns a bool rather than an error, so that callers can decide whether
// the string may be included in an error message, as it might contain secrets.
func hasUnclosedMacro(s string) bool {
	for pos := strings.IndexByte(s, '$'); pos != -1; pos = strings.IndexByte(s, '$') {
		next := strings.IndexByte(s[pos+1:], '$')
		if next == -1 {
			return true
		}
		s = s[pos+next+2:]
	}

	return false
}
