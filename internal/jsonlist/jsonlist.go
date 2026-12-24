// Package jsonlist holds the slice type that JSON output uses for a list that is
// always present.
package jsonlist

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// List encodes as a JSON array in every state. A plain nil slice encodes as null,
// so a reader of a plain slice must accept both.
type List[T any] []T

// MarshalJSON writes [] for a nil or an empty list.
func (list List[T]) MarshalJSON() ([]byte, error) {
	if len(list) == 0 {
		return []byte("[]"), nil
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	// The outer encoder decides about HTML; escaping here could not be undone.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode([]T(list)); err != nil {
		return nil, fmt.Errorf("encode list: %w", err)
	}
	return bytes.TrimSuffix(encoded.Bytes(), []byte("\n")), nil
}

// AlwaysPresent marks a type that never encodes as null.
func (List[T]) AlwaysPresent() {}
