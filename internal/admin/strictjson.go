package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"unicode/utf8"
)

// Strict JSON for the canonical admin documents (EM24): the policy here and
// the emergency documents in internal/admin/emergencyadmin, which cannot
// live in this package (internal/journal/emergency tests import
// internal/recovery/loss, which imports this package).

// CanonicalJSON re-encodes JSON with object keys sorted bytewise, numbers
// kept verbatim, no HTML escaping and no whitespace.
func CanonicalJSON(raw []byte) ([]byte, error) { return canonicalJSON(raw) }

// Scalar checks shared with internal/admin/emergencyadmin, the same
// spellings as the evidence and loss codecs: a nonzero lowercase UUID, a
// lowercase SHA-256 hex digest, a canonical decimal u64, a member of an
// enum and an RFC 3339 UTC time.

// CheckUUID refuses anything but a nonzero lowercase UUID.
func CheckUUID(s string) error { return checkUUID(s) }

// CheckHash refuses anything but 64 lowercase hex digits.
func CheckHash(s string) error { return checkHash(s) }

// CheckU64 refuses anything but a canonical decimal u64.
func CheckU64(s string) error { return checkU64(s) }

// CheckEnum refuses s unless allowed contains it.
func CheckEnum(what, s string, allowed []string) error { return checkEnum(what, s, allowed) }

// CheckTime refuses anything but canonical RFC 3339 UTC.
func CheckTime(s string) error { return checkTime(s) }

// StrictJSONKeys refuses oversized or invalid UTF-8 input, duplicate keys
// and nulls at any depth, unknown fields and trailing data, decodes into v
// and returns the sorted top-level keys exactly as spelled.
func StrictJSONKeys(data []byte, max int, v any) ([]string, error) {
	if len(data) > max || !utf8.Valid(data) {
		return nil, errors.New("admin: document is oversized or not UTF-8")
	}
	keys := map[string]bool{}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := walkJSON(d, keys); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("admin: trailing document data")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(keys)), nil
}

func strictJSON(data []byte, max int, v any) error {
	_, err := StrictJSONKeys(data, max, v)
	return err
}

// walkJSON reads one value; top, when not nil, collects the keys of a
// top-level object.
func walkJSON(d *json.Decoder, top map[string]bool) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case nil:
		return errors.New("admin: null in document")
	case json.Delim('['):
		for d.More() {
			if err := walkJSON(d, nil); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('{'):
		err = walkObject(d, top)
	}
	return err
}

func walkObject(d *json.Decoder, top map[string]bool) error {
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k, _ := t.(string)
		if seen[k] {
			return fmt.Errorf("admin: duplicate field %q", k)
		}
		seen[k] = true
		if err := walkJSON(d, nil); err != nil {
			return err
		}
	}
	if top != nil {
		maps.Copy(top, seen)
	}
	_, err := d.Token()
	return err
}
