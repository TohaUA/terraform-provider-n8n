// Package jsonsubset compares a JSON document with a copy that a server may
// have extended with default fields.
package jsonsubset

import (
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"strings"
)

// Decode parses exactly one JSON document and keeps numbers unrounded.
func Decode(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON document")
	}
	return v, nil
}

// ContainsJSON is Contains for encoded documents.
func ContainsJSON(remote, configured string) (bool, error) {
	r, err := Decode(remote)
	if err != nil {
		return false, err
	}
	c, err := Decode(configured)
	if err != nil {
		return false, err
	}
	return Contains(r, c), nil
}

// Contains reports whether every value in configured is present and equal in
// remote. Objects in remote may have extra keys; arrays must match in length.
func Contains(remote, configured any) bool {
	return contains(remote, configured, numbersEqual)
}

// ContainsRounded is Contains for a remote that stores numbers as float64, as
// n8n does. Numbers that become the same float64 are equal.
func ContainsRounded(remote, configured any) bool {
	return contains(remote, configured, floatsEqual)
}

func contains(remote, configured any, equal func(a, b json.Number) bool) bool {
	switch c := configured.(type) {
	case map[string]any:
		r, ok := remote.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range c {
			rv, ok := r[k]
			if !ok || !contains(rv, v, equal) {
				return false
			}
		}
		return true
	case []any:
		r, ok := remote.([]any)
		if !ok || len(r) != len(c) {
			return false
		}
		for i := range c {
			if !contains(r[i], c[i], equal) {
				return false
			}
		}
		return true
	case json.Number:
		r, ok := remote.(json.Number)
		return ok && equal(r, c)
	default:
		return remote == configured
	}
}

func numbersEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	// Expanding an exponent such as 1e999999999 exactly would exhaust memory.
	if strings.ContainsAny(a.String()+b.String(), "eE") {
		return floatsEqual(a, b)
	}
	x, okX := new(big.Rat).SetString(a.String())
	y, okY := new(big.Rat).SetString(b.String())
	return okX && okY && x.Cmp(y) == 0
}

func floatsEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, errX := a.Float64()
	y, errY := b.Float64()
	return errX == nil && errY == nil && x == y
}
