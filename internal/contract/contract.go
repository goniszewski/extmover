// Package contract defines the versioned JSON output contract shared by
// extmover's machine-readable commands (list --json, disks --json,
// version --json). Every JSON command prints exactly one envelope object
// with the contract version, the command name, and a generation timestamp,
// followed by the command's payload fields at the top level:
//
//	{
//	  "v": 1,
//	  "cmd": "list",
//	  "generated_at": "2026-09-11T08:30:00Z",
//	  "entries": [...]
//	}
//
// Compatibility rules:
//
//   - Additive tolerance: new fields may appear anywhere in the envelope or
//     payload without bumping v. Consumers must ignore unknown fields.
//   - Breaking policy: v increments only when an existing field changes
//     meaning, changes type, or is removed. Consumers must fail closed on an
//     unsupported v rather than guess at a newer shape.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// Version is the JSON output contract version emitted by this build.
const Version = 1

// Now is the clock used for generated_at. Tests replace it to keep output
// deterministic.
var Now = func() time.Time { return time.Now().UTC() }

// Envelope wraps a command payload. MarshalJSON spreads Payload's fields
// after the fixed envelope fields, so payloads stay flat at the top level of
// the object instead of nesting under a "payload" key. Payload must marshal
// to a JSON object (or be nil, for commands with no fields).
type Envelope struct {
	Cmd     string
	Payload any
}

// fixed is the envelope's own part of the object; the payload's fields are
// appended after it.
type fixed struct {
	V           int    `json:"v"`
	Cmd         string `json:"cmd"`
	GeneratedAt string `json:"generated_at"`
}

func (e Envelope) MarshalJSON() ([]byte, error) {
	f, err := marshalFlat(fixed{Version, e.Cmd, Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	if e.Payload == nil {
		return f, nil
	}
	rest, err := marshalFlat(e.Payload)
	if err != nil {
		return nil, fmt.Errorf("contract: marshal %s payload: %w", e.Cmd, err)
	}
	if len(rest) < 2 || rest[0] != '{' || rest[len(rest)-1] != '}' {
		return nil, fmt.Errorf("contract: %s payload must marshal to a JSON object", e.Cmd)
	}
	if len(rest) == 2 { // "{}" — nothing to spread
		return f, nil
	}
	out := make([]byte, 0, len(f)+1+len(rest))
	out = append(out, f[:len(f)-1]...) // drop envelope's closing '}'
	out = append(out, ',')
	out = append(out, rest[1:len(rest)-1]...) // payload members without braces
	return append(out, '}'), nil
}

// DecodeEnvelope parses an envelope the way a well-behaved consumer should:
// it fails closed on anything but the supported contract version and returns
// the command name plus the remaining payload members. Unknown fields are
// ignored (additive tolerance); "v" and "cmd" are required, "generated_at"
// is optional. The returned payload is the re-serialized map of the
// envelope's other members, so unknown fields have been dropped from it.
func DecodeEnvelope(data []byte) (cmd string, payload json.RawMessage, err error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return "", nil, fmt.Errorf("contract: envelope is not a JSON object: %w", err)
	}
	rawV, ok := members["v"]
	if !ok {
		return "", nil, fmt.Errorf(`contract: envelope missing required field "v"`)
	}
	var v int
	if err := json.Unmarshal(rawV, &v); err != nil {
		return "", nil, fmt.Errorf(`contract: field "v" must be a number: %w`, err)
	}
	if v != Version {
		return "", nil, fmt.Errorf("contract: unsupported version %d (consumer implements v%d); refusing to decode", v, Version)
	}
	rawCmd, ok := members["cmd"]
	if !ok {
		return "", nil, fmt.Errorf(`contract: envelope missing required field "cmd"`)
	}
	if err := json.Unmarshal(rawCmd, &cmd); err != nil {
		return "", nil, fmt.Errorf(`contract: field "cmd" must be a string: %w`, err)
	}
	delete(members, "v")
	delete(members, "cmd")
	delete(members, "generated_at")
	// map marshaling sorts keys, so the reference payload is deterministic.
	rest, err := json.Marshal(members)
	if err != nil {
		return "", nil, err
	}
	return cmd, rest, nil
}

// Encode renders the envelope with two-space indentation and a trailing
// newline. HTML escaping is disabled so path-like strings appear verbatim.
func Encode(cmd string, payload any) ([]byte, error) {
	// MarshalJSON is called directly: routing through json.Marshal would
	// re-escape &, <, > in the already-rendered bytes.
	compact, err := (Envelope{Cmd: cmd, Payload: payload}).MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Write renders Encode to w.
func Write(w io.Writer, cmd string, payload any) error {
	b, err := Encode(cmd, payload)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// marshalFlat marshals without HTML escaping so contract strings (paths,
// mount points) are emitted verbatim.
func marshalFlat(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
