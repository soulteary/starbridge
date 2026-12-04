// Package contract shares host-side guest parameter defaults and exact JSON numbers.
package contract

import (
	"encoding/json"
	"strconv"
	"strings"
)

const (
	DefaultListLimit = 500
	DefaultMaxDepth  = 6
	DefaultMaxNodes  = 300
	DefaultTimeoutMS = 10000
)

// JSONInteger accepts every JSON number with an exact int64 value, including
// 12.0 and 1.2e1. It never rounds through float64 or allocates an exponent-sized
// integer. Scanning and storage are linear in the already bounded input length.
func JSONInteger(number json.Number) (int64, bool) {
	text := string(number)
	negative := strings.HasPrefix(text, "-")
	if negative {
		text = text[1:]
	}
	digits, fraction, suffix, valid := jsonSignificand(text)
	if !valid {
		return 0, false
	}
	exponent, valid := jsonExponent(suffix, len(text)+20)
	if !valid {
		return 0, false
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0, true
	}
	trimmed := strings.TrimRight(digits, "0")
	scale := exponent - fraction + len(digits) - len(trimmed)
	if scale < 0 || len(trimmed)+scale > 19 {
		return 0, false
	}
	canonical := trimmed + strings.Repeat("0", scale)
	if negative {
		canonical = "-" + canonical
	}
	value, err := strconv.ParseInt(canonical, 10, 64)
	return value, err == nil
}

// jsonSignificand splits the integer and optional fractional digits from
// the exponent suffix. The integer part uses the JSON leading-zero rule.
func jsonSignificand(text string) (digits string, fraction int, suffix string, valid bool) {
	if len(text) == 0 || text[0] < '0' || text[0] > '9' {
		return "", 0, "", false
	}
	end := 1
	if text[0] != '0' {
		end += jsonDigitCount(text[1:])
	}
	digits, suffix = text[:end], text[end:]
	if len(suffix) > 0 && suffix[0] == '.' {
		fraction = jsonDigitCount(suffix[1:])
		if fraction == 0 {
			return "", 0, "", false
		}
		digits += suffix[1 : fraction+1]
		suffix = suffix[fraction+1:]
	}
	return digits, fraction, suffix, true
}

func jsonDigitCount(text string) int {
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return i
		}
	}
	return len(text)
}

// Saturate the exponent once it exceeds the number of significand digits.
func jsonExponent(text string, limit int) (int, bool) {
	if text == "" {
		return 0, true
	}
	if text[0] != 'e' && text[0] != 'E' {
		return 0, false
	}
	text = text[1:]
	negative := strings.HasPrefix(text, "-")
	if negative || strings.HasPrefix(text, "+") {
		text = text[1:]
	}
	if len(text) == 0 {
		return 0, false
	}
	value := 0
	for i := 0; i < len(text); i++ {
		digit := text[i] - '0'
		if digit > 9 {
			return 0, false
		}
		if value < limit {
			value = min(limit, value*10+int(digit))
		}
	}
	if negative {
		value = -value
	}
	return value, true
}
