// Package staffassistant validates proposals only. It has no business clients,
// provider credentials, persistence or capability to execute the proposed task.
package staffassistant

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

type Intent struct {
	V      int    `json:"v"`
	Action string `json:"action"`
	Key    string `json:"key"`
	Scope  string `json:"scope"`
}

var ErrInvalid = errors.New("unsupported")

func (i Intent) valid() bool {
	if i.V != 1 {
		return false
	}
	switch i.Action {
	case "summary":
		switch i.Key {
		case "outstanding", "settled", "not_registered", "passport_pending", "shuttle_out", "shuttle_back":
			return i.Scope == "event"
		}
	case "guide":
		return i.Scope == "event" && (i.Key == "check_in" || i.Key == "review")
	case "copy_proposal":
		return i.Scope == "event" && i.Key == "annual"
	case "notice_draft":
		return (i.Scope == "event" && i.Key == "not_registered") || (i.Scope == "current" && i.Key == "outstanding")
	case "clarify":
		return i.Scope == "none" && (i.Key == "audience" || i.Key == "direction")
	case "deny":
		return i.Scope == "none" && (i.Key == "sensitive" || i.Key == "mutation")
	}
	return false
}

// Decode also rejects duplicate and case-folded keys that json.Unmarshal accepts.
func Decode(data []byte) (Intent, error) {
	if len(data) > 512 {
		return Intent{}, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return Intent{}, ErrInvalid
	}
	var i Intent
	fields := map[string]any{"v": &i.V, "action": &i.Action, "key": &i.Key, "scope": &i.Scope}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return Intent{}, ErrInvalid
		}
		delete(fields, key)
	}
	if _, err := d.Token(); err != nil || len(fields) != 0 || !i.valid() {
		return Intent{}, ErrInvalid
	}
	if _, err := d.Token(); err != io.EOF {
		return Intent{}, ErrInvalid
	}
	return i, nil
}
