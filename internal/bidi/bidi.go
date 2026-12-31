// Package bidi removes the characters that can make displayed text read differently from what it is.
package bidi

import "strings"

// controls are embeddings, overrides and isolates (Trojan Source); ZWNJ and LRM/RLM stay.
var controls = strings.NewReplacer(
	"\u202A", "", "\u202B", "", "\u202C", "", "\u202D", "", "\u202E", "",
	"\u2066", "", "\u2067", "", "\u2068", "", "\u2069", "",
)

// Strip removes BiDi control characters; use it on any displayed text.
func Strip(s string) string { return controls.Replace(s) }
