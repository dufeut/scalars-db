// Package jsonx reads JSON with object key order kept and computes the
// RFC 8785 canonical form used for checksums.
//
// Values are nil, bool, json.Number, string, []any and *Object.
package jsonx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"

	"github.com/cyberphone/json-canonicalization/go/src/webpki.org/jsoncanonicalizer"
)

// Object is a JSON object that remembers the order of its keys.
type Object struct {
	keys []string
	m    map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object {
	return &Object{m: map[string]any{}}
}

// Keys returns the keys in order. The slice is a copy.
func (o *Object) Keys() []string {
	return append([]string(nil), o.keys...)
}

// Len returns the number of keys.
func (o *Object) Len() int { return len(o.keys) }

// Get returns the value of k.
func (o *Object) Get(k string) (any, bool) {
	v, ok := o.m[k]
	return v, ok
}

// Set sets k, appending it when it is new.
func (o *Object) Set(k string, v any) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}

// Insert sets k at position at (clamped to the ends). An existing k is moved.
func (o *Object) Insert(k string, v any, at int) {
	o.Delete(k)
	if at < 0 {
		at = 0
	}
	if at > len(o.keys) {
		at = len(o.keys)
	}
	o.keys = append(o.keys, "")
	copy(o.keys[at+1:], o.keys[at:])
	o.keys[at] = k
	o.m[k] = v
}

// Delete removes k if present.
func (o *Object) Delete(k string) {
	if _, ok := o.m[k]; !ok {
		return
	}
	delete(o.m, k)
	for i, kk := range o.keys {
		if kk == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			return
		}
	}
}

// Rename changes a key's name and keeps its position. It does nothing when
// from is absent or to already exists.
func (o *Object) Rename(from, to string) {
	v, ok := o.m[from]
	if !ok || from == to {
		return
	}
	if _, exists := o.m[to]; exists {
		return
	}
	for i, k := range o.keys {
		if k == from {
			o.keys[i] = to
			break
		}
	}
	delete(o.m, from)
	o.m[to] = v
}

// Clone returns a deep copy.
func (o *Object) Clone() *Object {
	c := &Object{keys: append([]string(nil), o.keys...), m: make(map[string]any, len(o.m))}
	for k, v := range o.m {
		c.m[k] = cloneValue(v)
	}
	return c
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case *Object:
		return x.Clone()
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cloneValue(e)
		}
		return out
	}
	return v
}

// Limits on a number as written, before anything computes with it: code that turns
// numbers into big ones must not be handed 1e1000000.
const (
	maxNumberLen = 100
	maxExponent  = 400
)

func checkNumber(n string) error {
	if len(n) > maxNumberLen {
		return fmt.Errorf("jsonx: a number of %d characters; %d is the limit", len(n), maxNumberLen)
	}
	if i := strings.IndexAny(n, "eE"); i >= 0 {
		if e, err := strconv.Atoi(n[i+1:]); err != nil || e < -maxExponent || e > maxExponent {
			return fmt.Errorf("jsonx: the exponent of %s is out of range", n)
		}
	} else if len(n) <= 15 {
		return nil // a double holds any 15 digits
	}
	// The canonical form writes numbers as doubles: one that changes there has
	// the checksum of another number.
	f, err := strconv.ParseFloat(n, 64)
	if err != nil {
		return fmt.Errorf("jsonx: the number %s is out of range", n)
	}
	written, ok := new(big.Rat).SetString(n)
	double, ok2 := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
	if !ok || !ok2 || written.Cmp(double) != 0 {
		return fmt.Errorf("jsonx: the number %s has more digits than a double keeps", n)
	}
	return nil
}

// checkText refuses U+0000, which Postgres cannot store in text or jsonb.
func checkText(s string) error {
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("jsonx: the text %q contains a NUL character", s)
	}
	return nil
}

// Decode parses one JSON value, keeping key order. It rejects duplicate keys,
// data after the value, text with a NUL and numbers a double does not hold.
func Decode(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("jsonx: data after top-level value")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		switch x := tok.(type) { // or nil or bool
		case json.Number:
			err = checkNumber(string(x))
		case string:
			err = checkText(x)
		}
		return tok, err
	}
	switch d {
	case '{':
		o := NewObject()
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := kt.(string)
			if err := checkText(k); err != nil {
				return nil, err
			}
			if _, dup := o.m[k]; dup {
				return nil, fmt.Errorf("jsonx: duplicate key %q", k)
			}
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			o.Set(k, v)
		}
		if _, err := dec.Token(); err != nil { // '}'
			return nil, err
		}
		return o, nil
	case '[':
		arr := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		if _, err := dec.Token(); err != nil { // ']'
			return nil, err
		}
		return arr, nil
	}
	return nil, fmt.Errorf("jsonx: unexpected delimiter %q", d)
}

// Marshal writes v as compact JSON with object key order kept.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := write(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func write(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(string(x))
	case string:
		return writeString(buf, x)
	case []any:
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := write(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case *Object:
		buf.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeString(buf, k); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := write(buf, x.m[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("jsonx: unsupported value type %T", v)
	}
	return nil
}

func writeString(buf *bytes.Buffer, s string) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	buf.Write(bytes.TrimRight(tmp.Bytes(), "\n"))
	return nil
}

// Canonical returns the RFC 8785 (JCS) form of v.
func Canonical(v any) ([]byte, error) {
	switch v.(type) {
	case *Object, []any:
		b, err := Marshal(v)
		if err != nil {
			return nil, err
		}
		return jsoncanonicalizer.Transform(b)
	}
	// The canonicalizer wants an object or array at the top: wrap a bare
	// value in an array and strip the brackets again.
	b, err := Marshal([]any{v})
	if err != nil {
		return nil, err
	}
	out, err := jsoncanonicalizer.Transform(b)
	if err != nil {
		return nil, err
	}
	return out[1 : len(out)-1], nil
}

// Equal reports whether a and b have the same canonical form.
func Equal(a, b any) bool {
	ca, err := Canonical(a)
	if err != nil {
		return false
	}
	cb, err := Canonical(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ca, cb)
}
