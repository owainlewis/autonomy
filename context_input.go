package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Require both fields explicitly; an omitted or null body must not erase
// persistent mission context. An intentionally empty string remains valid.
func (v *contextInput) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return errors.New("context must be an object")
	}
	var body *string
	var revision *int
	seen := map[string]bool{}
	for d.More() {
		token, e := d.Token()
		if e != nil {
			return e
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return errors.New("duplicate or invalid context field")
		}
		seen[key] = true
		switch key {
		case "body":
			if e = d.Decode(&body); e != nil {
				return e
			}
		case "expected_version":
			if e = d.Decode(&revision); e != nil {
				return e
			}
		default:
			return errors.New("unknown context field")
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return errors.New("invalid context object")
	}
	var extra any
	if err = d.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing context data")
	}
	if body == nil || revision == nil {
		return errors.New("body and expected_version must both be explicit and non-null")
	}
	v.Body = *body
	v.ExpectedVersion = *revision
	return nil
}
